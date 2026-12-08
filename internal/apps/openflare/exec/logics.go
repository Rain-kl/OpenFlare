// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package exec manages remote shell command execution tasks dispatched to edge nodes.
package exec

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	ofws "github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/google/uuid"
)

const (
	defaultExecTimeoutSeconds = 60
	maxExecTimeoutSeconds     = 600
	maxExecCommandLength      = 32768
	maxExecOutputLength       = 256 * 1024
	defaultExecListLimit      = maxExecHistoryCount
	maxExecListLimit          = maxExecHistoryCount
	nodeOnlineThreshold       = 60 * time.Second
)

// StatusView reports whether remote shell command dispatch is active on this server.
type StatusView struct {
	Enabled  bool `json:"enabled"`
	DemoMode bool `json:"demo_mode"`
}

// RunInput specifies a remote command execution request.
type RunInput struct {
	Command        string   `json:"command"`
	Clients        []string `json:"clients"`
	TimeoutSeconds int      `json:"timeout_seconds"`
}

// TaskResultView represents one node's execution result enriched with the node display name.
type TaskResultView struct {
	ID         uint       `json:"id,omitempty"`
	TaskID     string     `json:"task_id"`
	Client     string     `json:"client"`
	NodeName   string     `json:"node_name"`
	Result     string     `json:"result"`
	ExitCode   *int       `json:"exit_code"`
	FinishedAt *time.Time `json:"finished_at"`
	CreatedAt  time.Time  `json:"created_at"`
}

// TaskView represents a remote execution task with per-node results.
type TaskView struct {
	TaskID    string           `json:"task_id"`
	Command   string           `json:"command"`
	Clients   []string         `json:"clients"`
	CreatedBy uint             `json:"created_by"`
	CreatedAt time.Time        `json:"created_at"`
	Results   []TaskResultView `json:"results"`
}

// RunResponse reports task creation and per-node dispatch status.
type RunResponse struct {
	TaskID         string           `json:"task_id"`
	Command        string           `json:"command"`
	Clients        []string         `json:"clients"`
	OnlineClients  []string         `json:"online_clients"`
	OfflineClients []string         `json:"offline_clients"`
	CreatedAt      time.Time        `json:"created_at"`
	Results        []TaskResultView `json:"results"`
}

// GetStatus reports the runtime enablement state of remote shell command execution.
func GetStatus() StatusView {
	demoMode := config.Config != nil && config.Config.DemoMode
	enabled := config.Config != nil && config.Config.EnableWebShell && !demoMode
	return StatusView{
		Enabled:  enabled,
		DemoMode: demoMode,
	}
}

// RunCommand persists a remote execution task in Redis and dispatches it to target edge nodes.
func RunCommand(ctx context.Context, userID uint, input RunInput) (*RunResponse, error) {
	if config.Config == nil || !config.Config.EnableWebShell || config.Config.DemoMode {
		return nil, ErrWebShellDisabled
	}
	requestedClients, err := validateRunInput(input)
	if err != nil {
		return nil, err
	}

	timeoutSeconds := normalizeExecTimeout(input.TimeoutSeconds)
	nodes, err := cpnode.ListNodesByNodeIDs(ctx, requestedClients)
	if err != nil {
		return nil, err
	}
	nodeByID := make(map[string]cpnode.OpenFlareNode, len(nodes))
	for _, n := range nodes {
		nodeByID[n.NodeID] = n
	}

	validClients := make([]string, 0, len(requestedClients))
	for _, clientID := range requestedClients {
		if _, ok := nodeByID[clientID]; ok {
			validClients = append(validClients, clientID)
		}
	}
	if len(validClients) == 0 {
		return nil, newValidationError(errExecNoValidClients)
	}

	now := time.Now().UTC()
	taskID := "exec-" + uuid.NewString()
	initialResults := make(map[string]taskResultRecord, len(validClients))
	dispatchTargets := make([]string, 0, len(validClients))
	offlineClients := make([]string, 0)

	for _, clientID := range validClients {
		n := nodeByID[clientID]
		switch {
		case n.IsQuarantined():
			exitCode := -1
			finished := now
			initialResults[clientID] = taskResultRecord{
				Result:     errExecNodeQuarantined,
				ExitCode:   &exitCode,
				FinishedAt: &finished,
			}
			offlineClients = append(offlineClients, clientID)
		case !isNodeReachable(&n, now):
			exitCode := -1
			finished := now
			initialResults[clientID] = taskResultRecord{
				Result:     errExecNodeOffline,
				ExitCode:   &exitCode,
				FinishedAt: &finished,
			}
			offlineClients = append(offlineClients, clientID)
		default:
			initialResults[clientID] = taskResultRecord{}
			dispatchTargets = append(dispatchTargets, clientID)
		}
	}

	task := &taskRecord{
		TaskID:    taskID,
		Clients:   validClients,
		Command:   input.Command,
		CreatedBy: userID,
		CreatedAt: now,
	}
	// Persist before dispatching so fast command completions never race task creation.
	if err := createExecTask(ctx, task, initialResults); err != nil {
		return nil, err
	}

	onlineClients := make([]string, 0, len(dispatchTargets))
	dispatch := protocol.RemoteExecDispatch{
		TaskID:         taskID,
		Command:        input.Command,
		TimeoutSeconds: timeoutSeconds,
	}
	for _, clientID := range dispatchTargets {
		if ofws.DispatchRemoteExec(ctx, clientID, dispatch) {
			onlineClients = append(onlineClients, clientID)
			continue
		}
		offlineClients = append(offlineClients, clientID)
		finished := time.Now().UTC()
		if saveErr := saveExecTaskResult(ctx, taskID, clientID, errExecNodeDisconnected, -1, finished); saveErr != nil {
			logger.WarnF(ctx, "[Exec] failed to mark disconnected client result task=%s node=%s: %v", taskID, clientID, saveErr)
		}
		exitCode := -1
		initialResults[clientID] = taskResultRecord{
			Result:     errExecNodeDisconnected,
			ExitCode:   &exitCode,
			FinishedAt: &finished,
		}
	}

	nameByID := make(map[string]string, len(validClients))
	for _, clientID := range validClients {
		nameByID[clientID] = nodeByID[clientID].Name
	}
	view := buildTaskView(task, initialResults, nameByID)

	return &RunResponse{
		TaskID:         taskID,
		Command:        task.Command,
		Clients:        validClients,
		OnlineClients:  onlineClients,
		OfflineClients: offlineClients,
		CreatedAt:      now,
		Results:        view.Results,
	}, nil
}

// RecordResult persists a node's reported remote execution output and exit code.
func RecordResult(ctx context.Context, nodeID string, payload protocol.RemoteExecResultPayload) error {
	nodeID = strings.TrimSpace(nodeID)
	taskID := strings.TrimSpace(payload.TaskID)
	if nodeID == "" || taskID == "" {
		return newValidationError(errExecResultInvalid)
	}
	output := payload.Result
	if len(output) > maxExecOutputLength {
		output = output[:maxExecOutputLength] + "\n...[output truncated]"
	}
	finishedAt := parseRFC3339OrNow(payload.FinishedAt)
	return saveExecTaskResult(ctx, taskID, nodeID, output, payload.ExitCode, finishedAt)
}

// ListTasks returns recent remote execution tasks enriched with node names (capped at 20).
func ListTasks(ctx context.Context, limit int) ([]*TaskView, error) {
	if limit <= 0 {
		limit = defaultExecListLimit
	}
	if limit > maxExecListLimit {
		limit = maxExecListLimit
	}
	tasks, resultsByTask, err := listExecTasks(ctx, limit)
	if err != nil {
		return nil, err
	}
	nodeIDSet := make(map[string]struct{})
	for _, task := range tasks {
		for _, c := range task.Clients {
			nodeIDSet[c] = struct{}{}
		}
		for clientID := range resultsByTask[task.TaskID] {
			nodeIDSet[clientID] = struct{}{}
		}
	}
	nameByID := loadNodeNames(ctx, nodeIDSet)
	views := make([]*TaskView, 0, len(tasks))
	for _, task := range tasks {
		views = append(views, buildTaskView(task, resultsByTask[task.TaskID], nameByID))
	}
	return views, nil
}

// GetTask loads one remote execution task with its per-node results and node names.
func GetTask(ctx context.Context, taskID string) (*TaskView, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, newValidationError(errExecTaskIDRequired)
	}
	task, results, err := getExecTaskByID(ctx, taskID)
	if err != nil {
		return nil, err
	}
	nodeIDSet := make(map[string]struct{}, len(task.Clients)+len(results))
	for _, c := range task.Clients {
		nodeIDSet[c] = struct{}{}
	}
	for clientID := range results {
		nodeIDSet[clientID] = struct{}{}
	}
	nameByID := loadNodeNames(ctx, nodeIDSet)
	return buildTaskView(task, results, nameByID), nil
}

// DeleteTask deletes one remote execution task and its results.
func DeleteTask(ctx context.Context, taskID string) error {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return newValidationError(errExecTaskIDRequired)
	}
	return deleteExecTask(ctx, taskID)
}

func buildTaskView(task *taskRecord, resultsMap map[string]taskResultRecord, nameByID map[string]string) *TaskView {
	clients := slices.Clone(task.Clients)
	if clients == nil {
		clients = []string{}
	}
	results := make([]TaskResultView, 0, max(len(clients), len(resultsMap)))
	seen := make(map[string]struct{}, len(clients))
	for _, clientID := range clients {
		rec, ok := resultsMap[clientID]
		if !ok {
			continue
		}
		seen[clientID] = struct{}{}
		results = append(results, TaskResultView{
			TaskID:     task.TaskID,
			Client:     clientID,
			NodeName:   nameByID[clientID],
			Result:     rec.Result,
			ExitCode:   rec.ExitCode,
			FinishedAt: rec.FinishedAt,
			CreatedAt:  task.CreatedAt,
		})
	}
	if len(resultsMap) > len(seen) {
		extraClients := make([]string, 0, len(resultsMap)-len(seen))
		for clientID := range resultsMap {
			if _, ok := seen[clientID]; !ok {
				extraClients = append(extraClients, clientID)
			}
		}
		sort.Strings(extraClients)
		for _, clientID := range extraClients {
			rec := resultsMap[clientID]
			results = append(results, TaskResultView{
				TaskID:     task.TaskID,
				Client:     clientID,
				NodeName:   nameByID[clientID],
				Result:     rec.Result,
				ExitCode:   rec.ExitCode,
				FinishedAt: rec.FinishedAt,
				CreatedAt:  task.CreatedAt,
			})
		}
	}
	return &TaskView{
		TaskID:    task.TaskID,
		Command:   task.Command,
		Clients:   clients,
		CreatedBy: task.CreatedBy,
		CreatedAt: task.CreatedAt,
		Results:   results,
	}
}

func loadNodeNames(ctx context.Context, idSet map[string]struct{}) map[string]string {
	out := make(map[string]string, len(idSet))
	if len(idSet) == 0 {
		return out
	}
	ids := make([]string, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	nodes, err := cpnode.ListNodesByNodeIDs(ctx, ids)
	if err != nil {
		logger.WarnF(ctx, "[Exec] failed to resolve node names for remote exec tasks: %v", err)
		return out
	}
	for _, n := range nodes {
		out[n.NodeID] = n.Name
	}
	return out
}

func isNodeReachable(n *cpnode.OpenFlareNode, now time.Time) bool {
	if ofws.IsAgentConnected(n.NodeID) {
		return true
	}
	if n.LastSeenAt == nil || n.LastSeenAt.IsZero() {
		return false
	}
	return now.Sub(*n.LastSeenAt) <= nodeOnlineThreshold
}

func validateRunInput(input RunInput) ([]string, error) {
	if strings.TrimSpace(input.Command) == "" {
		return nil, newValidationError(errExecCommandRequired)
	}
	if len(input.Command) > maxExecCommandLength {
		return nil, newValidationError(errExecCommandTooLong)
	}
	clients := dedupeStrings(input.Clients)
	if len(clients) == 0 {
		return nil, newValidationError(errExecClientsRequired)
	}
	return clients, nil
}

func normalizeExecTimeout(timeout int) int {
	if timeout <= 0 {
		return defaultExecTimeoutSeconds
	}
	if timeout > maxExecTimeoutSeconds {
		return maxExecTimeoutSeconds
	}
	return timeout
}

func dedupeStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func parseRFC3339OrNow(raw string) time.Time {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Now().UTC()
	}
	if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return parsed.UTC()
	}
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return parsed.UTC()
	}
	return time.Now().UTC()
}
