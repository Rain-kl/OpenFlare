// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netintel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/hibiken/asynq"
)

const (
	// NetIntelSyncTask is the Asynq task name for NetIntel dataset synchronization.
	NetIntelSyncTask = "openflare:netintel_sync"
	// TaskTypeNetIntelSync is the admin task type for NetIntel dataset synchronization.
	TaskTypeNetIntelSync = "of_netintel_sync"
)

// SyncPayload configures an on-demand or scheduled NetIntel dataset sync run.
type SyncPayload struct {
	Force bool `json:"force"`
}

// NetIntelSyncMeta describes the NetIntel dataset sync task in the admin task catalog.
var NetIntelSyncMeta = task.TaskMeta{
	Type:         TaskTypeNetIntelSync,
	AsynqTask:    NetIntelSyncTask,
	Name:         "OpenFlare network intelligence database sync",
	Description:  "Synchronize GeoIP/ASN MMDB, bgp.tools routing tables, and optional CAIDA AS relationships, then reload in-memory datasets",
	SupportsTime: false,
	MaxRetry:     task.DefaultMaxRetry,
	Queue:        task.QueueDefault,
	Retryable:    true,
	Params: []task.TaskParam{
		{
			Name:        "force",
			Label:       "Force redownload",
			Type:        "boolean",
			Required:    false,
			Description: "Bypass freshness window and force redownloading upstream NetIntel files",
		},
	},
}

// SyncHandler executes Asynq jobs for NetIntel database synchronization.
type SyncHandler struct{}

// ValidatePayload normalizes optional JSON parameters for NetIntel sync jobs.
func (h *SyncHandler) ValidatePayload(payload []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.Marshal(SyncPayload{})
	}
	var req SyncPayload
	if err := json.Unmarshal(trimmed, &req); err != nil {
		return nil, fmt.Errorf("invalid netintel sync payload: %w", err)
	}
	return json.Marshal(req)
}

// Execute runs dataset synchronization, hot reload, and missing node ASN backfill.
func (h *SyncHandler) Execute(ctx context.Context, payload []byte) (*task.TaskResult, error) {
	normalized, err := h.ValidatePayload(payload)
	if err != nil {
		return nil, task.PermanentError(err.Error())
	}
	var req SyncPayload
	if err = json.Unmarshal(normalized, &req); err != nil {
		return nil, task.PermanentError(err.Error())
	}

	task.AppendLog(ctx, "Starting NetIntel dataset sync (force=%t)", req.Force)
	summary, err := SyncDatasets(ctx, req.Force)
	if err != nil {
		if summary != nil {
			if detailBytes, mErr := json.Marshal(summary); mErr == nil {
				task.AppendLog(ctx, "NetIntel sync error summary: %s", string(detailBytes))
			}
		}
		task.AppendLog(ctx, "NetIntel dataset sync failed: %v", err)
		if errors.Is(err, asynq.SkipRetry) {
			return nil, task.PermanentError(err.Error())
		}
		return nil, err
	}

	detailBytes, err := json.Marshal(summary)
	if err != nil {
		return nil, err
	}
	if summary.Skipped {
		msg := "Network quality analysis is disabled; skipped NetIntel dataset sync"
		task.AppendLog(ctx, "%s", msg)
		return &task.TaskResult{
			Message: msg,
			Detail:  string(detailBytes),
		}, nil
	}
	msg := fmt.Sprintf(
		"NetIntel sync finished: updated=%d skipped=%d errors=%d backfilled_nodes=%d (%dms)",
		len(summary.UpdatedFiles),
		len(summary.SkippedFiles),
		len(summary.Errors),
		summary.BackfilledNodes,
		summary.DurationMs,
	)
	task.AppendLog(ctx, "%s", msg)
	return &task.TaskResult{
		Message: msg,
		Detail:  string(detailBytes),
	}, nil
}

// RegisterTasks registers NetIntel async task handlers and metadata.
func RegisterTasks() {
	task.RegisterAll(
		task.Definition{Type: NetIntelSyncTask, Handler: &SyncHandler{}, Meta: NetIntelSyncMeta},
	)
}
