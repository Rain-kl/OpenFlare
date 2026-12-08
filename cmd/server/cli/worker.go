// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"context"
	"log"

	"github.com/Rain-kl/OpenFlare/internal/infra/task/worker"
	"github.com/Rain-kl/OpenFlare/internal/platform/bootstrap"
	"github.com/spf13/cobra"
)

var workerCmd = &cobra.Command{
	Use:   "worker",
	Short: "wavelet Worker",
	RunE: func(_ *cobra.Command, _ []string) error {
		return runSingleService("Worker", bootstrap.RegisterWorker, bootstrap.Options{}, func(ctx context.Context) error {
			log.Println("[Worker] Starting task processing service")
			return worker.StartWorker(ctx)
		})
	},
}
