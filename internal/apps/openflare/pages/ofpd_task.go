// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package pages

import (
	"context"
	"time"

	"github.com/Rain-kl/Wavelet/internal/infra/task"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"github.com/Rain-kl/Wavelet/pkg/logger"
	"github.com/google/uuid"
)

const (
	ofpdBackfillTask   = "openflare:pages_ofpd_backfill"
	ofpdBuildLease     = 35 * time.Minute
	ofpdRetryDelay     = 10 * time.Minute
	ofpdCleanupTimeout = 10 * time.Second
)

var ofpdBackfillMeta = task.TaskMeta{
	Type:         "of_pages_ofpd_backfill",
	AsynqTask:    ofpdBackfillTask,
	Name:         "Prepare OpenFlare Pages delivery artifact",
	Description:  "Build and register one OFPD artifact for an existing Pages deployment",
	MaxRetry:     0,
	Queue:        task.QueueDefault,
	Retryable:    false,
	InternalOnly: true,
}

type ofpdBackfillHandler struct{}

func (*ofpdBackfillHandler) Execute(ctx context.Context, _ []byte) (*task.TaskResult, error) {
	now := time.Now().UTC()
	token := uuid.NewString()
	deployment, err := repository.ClaimNextPagesOFPD(ctx, now, now.Add(ofpdBuildLease), token)
	if err != nil {
		return nil, err
	}
	if deployment == nil {
		return &task.TaskResult{Message: "No Pages delivery artifact is due"}, nil
	}
	task.AppendLog(ctx, "Preparing Pages deployment %d", deployment.ID)
	if err := prepareOFPD(ctx, deployment, token); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), ofpdCleanupTimeout)
		defer cancel()
		if deferErr := repository.DeferPagesOFPD(cleanup, deployment.ID, token, time.Now().UTC().Add(ofpdRetryDelay)); deferErr != nil {
			logger.ErrorF(cleanup, "[Pages] release OFPD build claim: deployment_id=%d error=%v", deployment.ID, deferErr)
		}
		return nil, err
	}
	return &task.TaskResult{Message: "Pages delivery artifact prepared"}, nil
}
