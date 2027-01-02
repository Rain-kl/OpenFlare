// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package bootstrap

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	admin_push "github.com/Rain-kl/OpenFlare/internal/apps/admin/push"
	cf "github.com/Rain-kl/OpenFlare/internal/apps/openflare/cloudflare"
	openflaretasks "github.com/Rain-kl/OpenFlare/internal/apps/openflare/tasks"
	cpinbox "github.com/Rain-kl/OpenFlare/internal/controlplane/inbox"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	inboxSourceNodeConnection = "node_connection"
	inboxSourceNodeHealth     = "node_health"
	inboxSourceTaskExecution  = "task_execution"
	inboxMaxErrorSummaryRunes = 240
)

var (
	registerInboxForwardingOnce sync.Once
	registerInboxNodeOnce       sync.Once
	registerInboxTaskOnce       sync.Once
)

var criticalTaskTypes = map[string]bool{
	openflaretasks.LogDBSwitchTask: true,
	cf.FailoverCheckTask:           true,
}

// RegisterInboxForwardingListener wires newly created inbox messages to push forwarding evaluation.
func RegisterInboxForwardingListener() {
	registerInboxForwardingOnce.Do(func() {
		listener.OnInboxMessageCreated(admin_push.HandleInboxMessageCreated)
	})
}

// RegisterInboxNodeListeners subscribes inbox publishing to node connection and runtime health transitions.
func RegisterInboxNodeListeners() {
	registerInboxNodeOnce.Do(func() {
		listener.OnNodeConnectionChanged(handleInboxNodeConnectionChanged)
		listener.OnNodeHealthChanged(handleInboxNodeHealthChanged)
	})
}

func registerInboxTaskListener() {
	registerInboxTaskOnce.Do(func() {
		task.OnTaskCompleted(handleInboxTaskCompleted)
	})
}

func nodeDisplayLabel(event listener.NodeStatusChange) string {
	name := strings.TrimSpace(event.NodeName)
	if name != "" && name != event.NodeID {
		return fmt.Sprintf("%s (%s)", name, event.NodeID)
	}
	return event.NodeID
}

func nodeDetailLink(recordID uint, nodeType string) (string, string) {
	if nodeType == "compute_node" {
		if recordID == 0 {
			return "/nodes/compute", "View nodes"
		}
		return fmt.Sprintf("/nodes/compute/detail?id=%d", recordID), "View node details"
	}
	if recordID == 0 {
		return "/nodes", "View nodes"
	}
	return fmt.Sprintf("/nodes/detail?id=%d", recordID), "View node details"
}

func handleInboxNodeConnectionChanged(ctx context.Context, event listener.NodeStatusChange) {
	if event.PreviousStatus == "" || event.PreviousStatus == "pending" {
		return
	}
	label := nodeDisplayLabel(event)
	link, linkText := nodeDetailLink(event.RecordID, event.NodeType)
	var msg cpinbox.Message
	switch {
	case event.PreviousStatus == "online" && event.Status == "offline":
		msg = cpinbox.Message{
			EventID:  fmt.Sprintf("node:%s:offline:%d", event.NodeID, event.OccurredAt.UTC().UnixNano()),
			Source:   inboxSourceNodeConnection,
			Priority: cpinbox.P1,
			Title:    fmt.Sprintf("Node offline: %s", label),
			Content:  fmt.Sprintf("Node %s exceeded the heartbeat timeout and transitioned from online to offline.\n\nCheck host network connectivity and the node process status.", label),
			Link:     link,
			LinkText: linkText,
		}
	case event.PreviousStatus == "offline" && event.Status == "online":
		msg = cpinbox.Message{
			EventID:  fmt.Sprintf("node:%s:online:%d", event.NodeID, event.OccurredAt.UTC().UnixNano()),
			Source:   inboxSourceNodeConnection,
			Priority: cpinbox.P3,
			Title:    fmt.Sprintf("Node back online: %s", label),
			Content:  fmt.Sprintf("Node %s resumed sending heartbeats and is now online.", label),
			Link:     link,
			LinkText: linkText,
		}
	default:
		return
	}
	publishInboxMessageBestEffort(ctx, msg)
}

func handleInboxNodeHealthChanged(ctx context.Context, event listener.NodeStatusChange) {
	label := nodeDisplayLabel(event)
	link, linkText := nodeDetailLink(event.RecordID, event.NodeType)
	var msg cpinbox.Message
	switch {
	case event.Status == "unhealthy":
		msg = cpinbox.Message{
			EventID:  fmt.Sprintf("node:%s:edge_unhealthy:%d", event.NodeID, event.OccurredAt.UTC().UnixNano()),
			Source:   inboxSourceNodeHealth,
			Priority: cpinbox.P1,
			Title:    fmt.Sprintf("Edge service unhealthy: %s", label),
			Content:  fmt.Sprintf("Node %s reported an unhealthy edge runtime status (previous: %s).\n\nReview service status and health events on the node detail page.", label, event.PreviousStatus),
			Link:     link,
			LinkText: linkText,
		}
	case event.PreviousStatus == "unhealthy" && event.Status == "healthy":
		msg = cpinbox.Message{
			EventID:  fmt.Sprintf("node:%s:edge_healthy:%d", event.NodeID, event.OccurredAt.UTC().UnixNano()),
			Source:   inboxSourceNodeHealth,
			Priority: cpinbox.P3,
			Title:    fmt.Sprintf("Edge service recovered: %s", label),
			Content:  fmt.Sprintf("Node %s reported that its edge runtime health status returned to healthy.", label),
			Link:     link,
			LinkText: linkText,
		}
	default:
		return
	}
	publishInboxMessageBestEffort(ctx, msg)
}

func handleInboxTaskCompleted(ctx context.Context, execution *model.TaskExecution, _ *task.TaskResult, execErr error) {
	if execution == nil || execErr == nil {
		return
	}
	if execution.TaskType == admin_push.SendNotificationTask {
		return
	}
	if !task.IsFinalFailure(ctx, execution, execErr) {
		return
	}

	priority := cpinbox.P2
	if criticalTaskTypes[execution.TaskType] {
		priority = cpinbox.P1
	}
	taskName := strings.TrimSpace(execution.TaskName)
	if taskName == "" {
		taskName = execution.TaskType
	}
	errSummary := sanitizeTaskErrorSummary(execErr.Error())
	retryInfo := fmt.Sprintf("retries %d/%d", execution.RetryCount, execution.MaxRetry)
	if !execution.Retryable || execution.MaxRetry <= 0 {
		retryInfo = "non-retryable"
	}

	msg := cpinbox.Message{
		EventID:  fmt.Sprintf("task:%s:failed", execution.TaskID),
		Source:   inboxSourceTaskExecution,
		Priority: priority,
		Title:    fmt.Sprintf("Background task failed: %s", taskName),
		Content:  fmt.Sprintf("Task %s (type: %s, %s) failed permanently.\n\nError summary: %s\n\nCheck task execution records for details.", taskName, execution.TaskType, retryInfo, errSummary),
		Link:     "/admin/tasks?tab=executions",
		LinkText: "View task records",
	}
	publishInboxMessageBestEffort(ctx, msg)
}

func sanitizeTaskErrorSummary(raw string) string {
	line := strings.TrimSpace(raw)
	if idx := strings.IndexAny(line, "\r\n"); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	if line == "" {
		return "unknown error"
	}
	if utf8.RuneCountInString(line) > inboxMaxErrorSummaryRunes {
		runes := []rune(line)
		return string(runes[:inboxMaxErrorSummaryRunes]) + "..."
	}
	return line
}

func publishInboxMessageBestEffort(ctx context.Context, msg cpinbox.Message) {
	if _, err := cpinbox.Publish(context.WithoutCancel(ctx), msg); err != nil {
		logger.ErrorF(ctx, "[Inbox] failed to publish message source=%s event_id=%s: %v", msg.Source, msg.EventID, err)
	}
}
