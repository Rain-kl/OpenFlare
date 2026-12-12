// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"context"
	"fmt"
	"log"
	"os/signal"
	"syscall"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/migrator"
	"github.com/Rain-kl/OpenFlare/internal/platform/bootstrap"
	"github.com/Rain-kl/OpenFlare/internal/platform/buildinfo"
	"github.com/Rain-kl/OpenFlare/internal/platform/upgrade"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/Rain-kl/OpenFlare/pkg/trace"
	"github.com/spf13/cobra"
)

const traceShutdownTimeout = 10 * time.Second

type migrationState struct {
	relationalDB migrator.Report
	clickHouseDB migrator.Report
	appUpgrade   upgrade.ReconcileReport
}

var rootCmd = &cobra.Command{
	Use: "wavelet",
	PersistentPreRun: func(_ *cobra.Command, _ []string) {
		logger.Init(logger.Config{
			Level:      config.Config.Log.Level,
			Format:     config.Config.Log.Format,
			Output:     config.Config.Log.Output,
			FilePath:   config.Config.Log.FilePath,
			MaxSize:    config.Config.Log.MaxSize,
			MaxAge:     config.Config.Log.MaxAge,
			MaxBackups: config.Config.Log.MaxBackups,
			Compress:   config.Config.Log.Compress,
		})
		trace.Init(trace.Config{
			AppName:        config.Config.App.AppName,
			SamplingRate:   config.Config.Otel.SamplingRate,
			TracerName:     config.Config.Otel.TracerName,
			ExportProtocol: config.Config.Otel.ExportProtocol,
		})
	},
	PersistentPostRun: func(_ *cobra.Command, _ []string) {
		shutdownTraceProvider()
	},
	Run: func(cmd *cobra.Command, args []string) {
		// 无参数时默认以融合模式启动所有服务
		allCmd.Run(cmd, args)
	},
}

func runAllMigrations() migrationState {
	// Lock before reading Goose versions, including the first installation.
	ctx := context.Background()
	unlock, err := upgrade.AcquireStartupLock(ctx, db.DB(db.WithPrimaryReads(ctx)))
	if err != nil {
		log.Fatalf("[Upgrade] migration lock failed: %v", err)
	}
	defer unlock()

	return migrationState{
		relationalDB: migrator.Migrate(),
		clickHouseDB: migrator.MigrateClickHouse(),
	}
}

func prepareServiceRuntime(register func(), opts bootstrap.Options) migrationState {
	migrations := runAllMigrations()
	register()
	runBootstrap(opts)
	migrations.appUpgrade = runUpgradeReconciliation(migrations.relationalDB)
	return migrations
}

func runUpgradeReconciliation(relationalDB migrator.Report) upgrade.ReconcileReport {
	ctx, span := trace.Start(context.Background(), "upgrade.Reconcile")
	report, err := upgrade.Reconcile(ctx, upgrade.Options{
		FreshInstall: relationalDB.FreshInstall,
	})
	span.End()
	if err != nil {
		log.Fatalf("[Upgrade] reconciliation failed: %v", err)
	}
	return report
}

// Do not install signal handlers before migration/bootstrap: those operations
// do not support cancellation, so SIGTERM must retain its default exit action
// instead of being consumed while PostgreSQL is blocked on a DDL lock.
func serviceContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
}

func runSingleService(mode string, register func(), opts bootstrap.Options, start func(context.Context) error) error {
	migrations := prepareServiceRuntime(register, opts)
	ctx, stop := serviceContext()
	defer stop()
	printStartupBanner(startupState{
		mode:         mode,
		relationalDB: migrations.relationalDB,
		clickHouseDB: migrations.clickHouseDB,
		appUpgrade:   migrations.appUpgrade,
	})
	err := start(ctx)
	shutdownBootstrap()
	if err != nil {
		return fmt.Errorf("[%s] failed to start: %w", mode, err)
	}
	return nil
}

func shutdownBootstrap() {
	timeout := time.Duration(config.Config.App.GracefulShutdownTimeout) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	bootstrap.Stop(ctx)
}

func shutdownTraceProvider() {
	ctx, cancel := context.WithTimeout(context.Background(), traceShutdownTimeout)
	defer cancel()
	trace.Shutdown(ctx)
}

func init() {
	rootCmd.Version = buildinfo.Version
	rootCmd.CompletionOptions.DisableDefaultCmd = true
	rootCmd.AddCommand(
		allCmd,
		apiCmd,
		workerCmd,
		schedulerCmd,
		newResetPasswdCommand(),
		newRotateCredentialsCommand(),
		newRepairAccessCommand(),
	)
}

// Execute 执行根命令
func Execute() {
	if err := rootCmd.Execute(); err != nil {
		log.Fatalf("[CMD] execute failed; %s\n", err)
	}
}
