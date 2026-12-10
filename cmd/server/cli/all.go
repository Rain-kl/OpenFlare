// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package cli 提供 Server CLI 命令入口。
package cli

import (
	"context"
	"log"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/infra/task/scheduler"
	"github.com/Rain-kl/OpenFlare/internal/infra/task/worker"
	"github.com/Rain-kl/OpenFlare/internal/platform/bootstrap"
	"github.com/Rain-kl/OpenFlare/internal/router"
	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"
)

const valkeyRecoveryStartupTimeout = 2 * time.Minute

var recoverValkey bool

func init() {
	allCmd.Flags().BoolVar(&recoverValkey, "recover-valkey", false, "Reconcile a dedicated Valkey broker after quarantine recovery")
}

var allCmd = &cobra.Command{
	Use:   "all",
	Short: "Start API, Worker and Scheduler together",
	Run: func(_ *cobra.Command, _ []string) {
		log.Println("[All] Starting API, Worker and Scheduler")
		migrations := runAllMigrations()
		bootstrap.RegisterAll()
		if recoverValkey {
			recoveryCtx, cancelRecovery := context.WithTimeout(context.Background(), valkeyRecoveryStartupTimeout)
			err := task.ReconcileValkeyRecovery(recoveryCtx)
			cancelRecovery()
			if err != nil {
				log.Fatalf("[All] Valkey recovery reconciliation failed: %v", err)
			}
		}
		runBootstrap(bootstrap.Options{API: true})
		appUpgrade := runUpgradeReconciliation(migrations.relationalDB)

		ctx, stop := serviceContext()
		defer stop()
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		group, serviceCtx := errgroup.WithContext(ctx)

		group.Go(func() error {
			defer cancel()
			log.Println("[All] Starting API service")
			return router.Serve(serviceCtx, func() {
				printStartupBanner(startupState{
					mode:           "API + Worker + Scheduler",
					relationalDB:   migrations.relationalDB,
					clickHouseDB:   migrations.clickHouseDB,
					appUpgrade:     appUpgrade,
					listensForHTTP: true,
				})
			})
		})
		group.Go(func() error {
			defer cancel()
			log.Println("[All] Starting Worker service")
			return worker.StartWorker(serviceCtx)
		})
		group.Go(func() error {
			defer cancel()
			log.Println("[All] Starting Scheduler service")
			return scheduler.StartScheduler(serviceCtx)
		})
		if recoverValkey {
			group.Go(func() error {
				if task.WaitForValkeyRecovery(serviceCtx) {
					log.Println("[All] Valkey reset detected; stopping services to reconcile lost tasks on next startup")
					cancel()
				}
				return nil
			})
		}

		err := group.Wait()
		shutdownBootstrap()
		if err != nil {
			log.Fatalf("[All] service failed: %v", err)
		}
	},
}
