// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package cli 提供 Server CLI 命令入口。
package cli

import (
	"log"
	"sync"

	"github.com/Rain-kl/OpenFlare/internal/infra/task/scheduler"
	"github.com/Rain-kl/OpenFlare/internal/infra/task/worker"
	"github.com/Rain-kl/OpenFlare/internal/platform/bootstrap"
	"github.com/Rain-kl/OpenFlare/internal/router"
	"github.com/spf13/cobra"
)

var allCmd = &cobra.Command{
	Use:   "all",
	Short: "Start API, Worker and Scheduler together",
	Run: func(_ *cobra.Command, _ []string) {
		log.Println("[All] Starting API, Worker and Scheduler")
		migrations := prepareServiceRuntime(bootstrap.RegisterAll, bootstrap.Options{API: true})

		var wg sync.WaitGroup

		wg.Go(func() {
			log.Println("[All] Starting API service")
			router.Serve(func() {
				printStartupBanner(startupState{
					mode:           "API + Worker + Scheduler",
					relationalDB:   migrations.relationalDB,
					clickHouseDB:   migrations.clickHouseDB,
					listensForHTTP: true,
				})
			})
		})

		wg.Go(func() {
			log.Println("[All] Starting Worker service")
			if err := worker.StartWorker(); err != nil {
				log.Fatalf("[All] Failed to start Worker: %v\n", err)
			}
		})

		wg.Go(func() {
			log.Println("[All] Starting Scheduler service")
			if err := scheduler.StartScheduler(); err != nil {
				log.Fatalf("[All] Failed to start Scheduler: %v\n", err)
			}
		})

		wg.Wait()
		shutdownBootstrap()
	},
}
