// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tasks

import (
	"context"
	"fmt"
	"sync"
	"time"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/google/uuid"
)

const (
	// IntelligenceAnalysisTask identifies the Asynq task for batch IP threat analysis.
	IntelligenceAnalysisTask = "openflare:intelligence_analysis"
	// TaskTypeIntelligenceAnalysis is the admin task type and schedule key for IP analysis.
	TaskTypeIntelligenceAnalysis = "of_intelligence_analysis"

	intelligenceLeaseTTL        = 2 * time.Minute
	intelligenceSliceBudget     = 10 * time.Minute
	intelligencePageTimeout     = 30 * time.Second
	intelligencePageIdleDelay   = 100 * time.Millisecond
	intelligenceLogEveryPages   = 10
	intelligenceLogInterval     = 30 * time.Second
	intelligenceLeaseReleaseSLA = 5 * time.Second
)

// IntelligenceAnalysisMeta describes the resumable batch IP analysis task.
var IntelligenceAnalysisMeta = task.TaskMeta{
	Type:         TaskTypeIntelligenceAnalysis,
	AsynqTask:    IntelligenceAnalysisTask,
	Name:         "IP Threat Analysis",
	Description:  "Analyze retained access logs and compute unified IP threat posture assessments in resumable slices",
	SupportsTime: false,
	MaxRetry:     1,
	Queue:        task.QueueDefault,
	Retryable:    true,
	Timeout:      15 * time.Minute,
}

// IntelligenceAnalysisHandler processes pending and replay IP assessments in slices.
type IntelligenceAnalysisHandler struct{}

// Execute runs up to one time-bounded slice of IP analysis pages under a DB lease.
func (h *IntelligenceAnalysisHandler) Execute(ctx context.Context, _ []byte) (*task.TaskResult, error) {
	return h.execute(ctx, intelligenceSliceBudget, intelligencePageIdleDelay)
}

func (h *IntelligenceAnalysisHandler) execute(ctx context.Context, sliceBudget, pageDelay time.Duration) (*task.TaskResult, error) {
	skipMsg, err := checkIntelligenceRunnable(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return intelligenceShutdownResult(ctx, 0, 0), nil
		}
		return nil, err
	}
	if skipMsg != "" {
		return &task.TaskResult{Message: skipMsg}, nil
	}

	token := uuid.NewString()
	acquired, err := cpsecurity.AcquireAnalysisLease(ctx, token, intelligenceLeaseTTL)
	if err != nil {
		return nil, err
	}
	if !acquired {
		msg := "Another IP threat analysis worker holds the active lease; skipping"
		task.AppendLog(ctx, "%s", msg)
		return &task.TaskResult{Message: msg}, nil
	}

	var releaseOnce sync.Once
	lastErr := new(string)
	releaseLease := func() {
		releaseOnce.Do(func() {
			releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), intelligenceLeaseReleaseSLA)
			defer cancel()
			if relErr := cpsecurity.ReleaseAnalysisLease(releaseCtx, token, lastErr); relErr != nil {
				logger.WarnF(releaseCtx, "[OpenFlareTasks] release intelligence analysis lease failed: %v", relErr)
			}
		})
	}
	defer releaseLease()

	sliceStart := time.Now()
	lastLogAt := sliceStart
	var pages, totalConsumed int
	task.AppendLog(ctx, "Starting IP threat analysis batch (lease=%s)", token[:8])

	for {
		more, consumed, stopMsg, stepErr := runIntelligenceStep(ctx, token, pages, totalConsumed, lastErr)
		if stepErr != nil {
			if ctx.Err() != nil {
				return intelligenceShutdownResult(ctx, pages, totalConsumed), nil
			}
			return nil, stepErr
		}
		if stopMsg != "" {
			return &task.TaskResult{Message: stopMsg}, nil
		}

		pages++
		totalConsumed += consumed
		lastLogAt = logIntelligenceProgress(ctx, pages, consumed, totalConsumed, lastLogAt)

		if !more {
			msg := fmt.Sprintf("IP threat analysis completed (%d pages, %d addresses analyzed)", pages, totalConsumed)
			task.AppendLog(ctx, "%s", msg)
			return &task.TaskResult{Message: msg}, nil
		}
		if sliceBudget > 0 && time.Since(sliceStart) >= sliceBudget {
			return finishIntelligenceSlice(ctx, releaseLease, pages, totalConsumed), nil
		}
		if !waitIntelligencePageDelay(ctx, pageDelay) {
			return intelligenceShutdownResult(ctx, pages, totalConsumed), nil
		}
	}
}

func logIntelligenceProgress(ctx context.Context, pages, consumed, totalConsumed int, lastLogAt time.Time) time.Time {
	if pages == 1 || pages%intelligenceLogEveryPages == 0 || time.Since(lastLogAt) >= intelligenceLogInterval {
		task.AppendLog(ctx, "Processed page %d (page_addresses=%d, slice_addresses=%d)", pages, consumed, totalConsumed)
		return time.Now()
	}
	return lastLogAt
}

func finishIntelligenceSlice(ctx context.Context, releaseLease func(), pages, totalConsumed int) *task.TaskResult {
	releaseLease()
	if _, dispErr := task.DispatchTask(context.WithoutCancel(ctx), TaskTypeIntelligenceAnalysis, []byte("{}"), "continuation"); dispErr != nil {
		logger.WarnF(ctx, "[OpenFlareTasks] dispatch intelligence continuation failed (schedule will resume): %v", dispErr)
		task.AppendLog(ctx, "Slice budget reached; continuation dispatch deferred to schedule: %v", dispErr)
	} else {
		task.AppendLog(ctx, "Slice budget reached after %d pages (%d addresses); queued continuation slice", pages, totalConsumed)
	}
	return &task.TaskResult{
		Message: fmt.Sprintf("IP threat analysis slice finished (%d pages, %d addresses analyzed); continuation scheduled", pages, totalConsumed),
	}
}

func checkIntelligenceRunnable(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	values, err := settings.PrimaryValues(ctx, []string{model.ConfigKeyIntelligenceEngineEnabled, model.ConfigKeyLogDBMigration})
	if err != nil {
		return "", err
	}
	if values[model.ConfigKeyIntelligenceEngineEnabled] != "true" {
		msg := "IP threat analysis engine is disabled; skipping batch"
		task.AppendLog(ctx, "%s", msg)
		return msg, nil
	}
	if values[model.ConfigKeyLogDBMigration] == "migrating" {
		msg := "Log database migration is in progress; skipping batch"
		task.AppendLog(ctx, "%s", msg)
		return msg, nil
	}
	progress, err := cpsecurity.ReadProgress(ctx)
	if err != nil {
		return "", err
	}
	if progress.Paused {
		msg := "IP threat analysis is paused; preserving checkpoint"
		task.AppendLog(ctx, "%s", msg)
		return msg, nil
	}
	return "", nil
}

func runIntelligenceStep(ctx context.Context, token string, pages, totalConsumed int, lastErr *string) (bool, int, string, error) {
	if err := ctx.Err(); err != nil {
		return false, 0, "", err
	}
	renewed, renewErr := cpsecurity.RenewAnalysisLease(ctx, token, intelligenceLeaseTTL)
	if renewErr != nil {
		if ctx.Err() == nil {
			*lastErr = renewErr.Error()
			task.AppendLog(ctx, "Failed to renew IP analysis lease: %v", renewErr)
		}
		return false, 0, "", renewErr
	}
	if !renewed {
		msg := fmt.Sprintf("Stopping IP threat analysis: paused or lease superseded (%d pages, %d addresses analyzed)", pages, totalConsumed)
		task.AppendLog(ctx, "%s", msg)
		return false, 0, msg, nil
	}
	pageCtx, cancel := context.WithTimeout(ctx, intelligencePageTimeout)
	more, consumed, committed, pageErr := cpsecurity.AnalyzeNextPageWithLease(pageCtx, token)
	cancel()
	if pageErr != nil {
		if ctx.Err() == nil {
			*lastErr = pageErr.Error()
			task.AppendLog(ctx, "IP threat analysis page failed: %v", pageErr)
		}
		return false, 0, "", pageErr
	}
	if !committed {
		msg := fmt.Sprintf("Stopping IP threat analysis: checkpoint fenced by pause or policy change (%d pages, %d addresses analyzed)", pages, totalConsumed)
		task.AppendLog(ctx, "%s", msg)
		return false, 0, msg, nil
	}
	return more, consumed, "", nil
}

func intelligenceShutdownResult(ctx context.Context, pages, totalConsumed int) *task.TaskResult {
	var msg string
	if pages == 0 && totalConsumed == 0 {
		msg = "IP threat analysis stopping cleanly for shutdown"
	} else {
		msg = fmt.Sprintf("IP threat analysis stopping cleanly for shutdown (%d pages, %d addresses analyzed)", pages, totalConsumed)
	}
	task.AppendLog(context.WithoutCancel(ctx), "%s", msg)
	return &task.TaskResult{Message: msg}
}

func waitIntelligencePageDelay(ctx context.Context, pageDelay time.Duration) bool {
	if pageDelay <= 0 {
		return true
	}
	timer := time.NewTimer(pageDelay)
	select {
	case <-ctx.Done():
		timer.Stop()
		return false
	case <-timer.C:
		return true
	}
}
