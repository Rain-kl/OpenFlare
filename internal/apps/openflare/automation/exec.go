// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/exec"
)

// ExecRunBody specifies a remote shell command execution request.
type ExecRunBody struct {
	// Shell command to execute on the selected edge nodes.
	Command string `json:"command" binding:"required" minLength:"1" maxLength:"32768"`
	// Target node registration identifiers (node_id values from openflare_node_list).
	Clients []string `json:"clients" binding:"required"`
	// Per-node execution timeout in seconds (1 to 600; defaults to 60).
	TimeoutSeconds int `json:"timeout_seconds,omitempty" minimum:"1" maximum:"600"`
}

// ExecTaskList wraps recent remote execution tasks or one queried task.
type ExecTaskList struct {
	Results []*exec.TaskView `json:"results"`
	Task    *exec.TaskView   `json:"task,omitempty"`
}

func registerExecBindings(handlers map[string]operationFunc) {
	handlers["openflare_exec_run"] = runRemoteExec
	handlers["openflare_exec_list"] = listRemoteExecTasks
}

// @ID openflare_exec_run
// @Summary Dispatch a remote shell command to edge nodes
// @Description Create a remote execution task and dispatch the shell command over WebSocket to the selected online edge nodes. Poll completion with openflare_exec_list using the returned task_id. Pass node_id values from openflare_node_list in clients.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body ExecRunBody true "Remote command execution request"
// @Success 200 {object} OperationResponse{data=exec.RunResponse}
// @Failure 400,401,404,500 {object} OperationResponse
// @Failure 403 {object} OperationResponse "Insufficient permissions or remote execution disabled at startup"
// @x-automation {"cli":"exec run","scope":"exec:write","effect":"write","parameters":{"clients":{"minItems":1,"maxItems":200}}}
// @Router /api/v1/automation/exec [post]
func runRemoteExec(ctx context.Context, actor identity, input map[string]string) (any, *operationError) {
	var body ExecRunBody
	if err := decodeBodyFields("openflare_exec_run", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	res, err := exec.RunCommand(ctx, uint(actor.userID), exec.RunInput{
		Command:        body.Command,
		Clients:        body.Clients,
		TimeoutSeconds: body.TimeoutSeconds,
	})
	if errors.Is(err, exec.ErrWebShellDisabled) {
		return nil, &operationError{http.StatusForbidden, "WEBSHELL_DISABLED", err.Error()}
	}
	if exec.IsValidationError(err) {
		return nil, invalidArguments(err)
	}
	if err != nil {
		return nil, operationFailed(ctx, "persist remote execution task", err)
	}
	return res, nil
}

// @ID openflare_exec_list
// @Summary List recent remote execution tasks or inspect one task
// @Description Return recent remote execution tasks with per-node exit codes and outputs, or supply task_id to poll one task started by openflare_exec_run. This operation is read-only.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param task_id query string false "Optional remote execution task identifier from openflare_exec_run"
// @Param limit query integer false "Maximum number of tasks to return when task_id is omitted" minimum(1) maximum(200) default(50)
// @Success 200 {object} OperationResponse{data=ExecTaskList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"exec list","scope":"exec:read","effect":"read","parameters":{"task_id":{"pattern":"^[A-Za-z0-9_-]{4,64}$"}}}
// @Router /api/v1/automation/exec/tasks [get]
func listRemoteExecTasks(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	if taskID := strings.TrimSpace(input["task_id"]); taskID != "" {
		task, err := exec.GetTask(ctx, taskID)
		if err != nil {
			return nil, resourceFailure(ctx, "get remote execution task", err)
		}
		return ExecTaskList{Results: []*exec.TaskView{task}, Task: task}, nil
	}
	tasks, err := exec.ListTasks(ctx, inputInt(input, "limit"))
	if err != nil {
		return nil, operationFailed(ctx, "list remote execution tasks", err)
	}
	return ExecTaskList{Results: tasks}, nil
}

const maxMCPExecOutputBytes = 64 << 10

func limitMCPExecOutput(result any) bool {
	truncated := false
	remaining := maxMCPExecOutputBytes
	limit := func(task *exec.TaskView) {
		for i := range task.Results {
			row := &task.Results[i]
			if len(row.Result) > remaining {
				end := remaining
				for end > 0 && !utf8.RuneStart(row.Result[end]) {
					end--
				}
				row.Result = row.Result[:end]
				remaining = 0
				truncated = true
			} else {
				remaining -= len(row.Result)
			}
		}
	}
	switch result := result.(type) {
	case *exec.TaskView:
		limit(result)
	case ExecTaskList:
		for _, task := range result.Results {
			limit(task)
		}
	}
	return truncated
}
