// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package pages

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/google/uuid"
)

const (
	ofpdBackfillTask   = "openflare:pages_ofpd_backfill"
	ofpdBuildLease     = 5 * time.Minute
	ofpdRenewInterval  = time.Minute
	ofpdRetryDelay     = 10 * time.Minute
	ofpdCleanupTimeout = 10 * time.Second
)

var ofpdBackfillMeta = task.TaskMeta{
	Type:         "of_pages_ofpd_backfill",
	AsynqTask:    ofpdBackfillTask,
	Name:         "Prepare OpenFlare Pages delivery artifact",
	Description:  "Build an OFPD artifact for a Pages release or backfill the next pending artifact",
	MaxRetry:     0,
	Queue:        task.QueueDefault,
	Retryable:    false,
	InternalOnly: true,
}

type ofpdBuildPayload struct {
	DeploymentID uint `json:"deployment_id,omitempty"`
}

// An enqueue failure does not undo the release. The scheduled sweep recovers it.
func enqueueOFPDRelease(ctx context.Context, deploymentID uint) {
	if task.GetTaskMeta(ofpdBackfillMeta.Type) == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ofpdCleanupTimeout)
	defer cancel()
	payload, err := json.Marshal(ofpdBuildPayload{DeploymentID: deploymentID})
	if err == nil {
		_, err = task.DispatchTask(ctx, ofpdBackfillMeta.Type, payload, "pages_activation")
	}
	if err != nil {
		logger.WarnF(ctx, "[Pages] enqueue OFPD build: deployment_id=%d error=%v", deploymentID, err)
	}
}

type ofpdBackfillHandler struct{}

func (*ofpdBackfillHandler) Execute(ctx context.Context, payload []byte) (*task.TaskResult, error) {
	var input ofpdBuildPayload
	if len(payload) != 0 {
		if err := json.Unmarshal(payload, &input); err != nil {
			return nil, task.PermanentError(err.Error())
		}
	}
	now := time.Now().UTC()
	token := uuid.NewString()
	deployment, err := repository.ClaimPagesOFPD(ctx, input.DeploymentID, now, now.Add(ofpdBuildLease), token)
	if err != nil {
		return nil, err
	}
	if deployment == nil {
		return &task.TaskResult{Message: "No Pages delivery artifact is due"}, nil
	}
	task.AppendLog(ctx, "Preparing Pages deployment %d", deployment.ID)
	if err := prepareClaimedOFPD(ctx, deployment, token); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), ofpdCleanupTimeout)
		defer cancel()
		if deferErr := repository.DeferPagesOFPD(cleanup, deployment.ID, token, time.Now().UTC().Add(ofpdRetryDelay)); deferErr != nil {
			logger.ErrorF(cleanup, "[Pages] release OFPD build claim: deployment_id=%d error=%v", deployment.ID, deferErr)
		}
		return nil, err
	}
	websocket.NotifyAgentConfigChanged(ctx)
	return &task.TaskResult{Message: "Pages delivery artifact prepared"}, nil
}

func prepareClaimedOFPD(ctx context.Context, deployment *model.PagesDeployment, token string) error {
	ctx, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(ofpdRenewInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				now := time.Now().UTC()
				renewed, err := repository.RenewPagesOFPDClaim(ctx, deployment.ID, token, now, now.Add(ofpdBuildLease))
				if err != nil {
					cancel(err)
					return
				}
				if !renewed {
					cancel(errors.New("lost Pages OFPD build claim"))
					return
				}
			}
		}
	}()
	err := prepareOFPD(ctx, deployment, token)
	cause := context.Cause(ctx)
	cancel(nil)
	<-done
	if err != nil && cause != nil {
		return errors.Join(err, cause)
	}
	return err
}
