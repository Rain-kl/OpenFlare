// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"log"

	"github.com/Rain-kl/OpenFlare/internal/infra/task/scheduler"
	"github.com/Rain-kl/OpenFlare/internal/platform/bootstrap"
	"github.com/spf13/cobra"
)

var schedulerCmd = &cobra.Command{
	Use:   "scheduler",
	Short: "wavelet Scheduler",
	Run: func(_ *cobra.Command, _ []string) {
		runSingleService("Scheduler", bootstrap.RegisterScheduler, bootstrap.Options{}, func() error {
			log.Println("[Scheduler] Starting scheduled task service")
			return scheduler.StartScheduler()
		})
	},
}
