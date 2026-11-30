// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"

	admin_push "github.com/Rain-kl/Wavelet/internal/apps/admin/push"
	admin_status "github.com/Rain-kl/Wavelet/internal/apps/admin/status"
	"github.com/Rain-kl/Wavelet/internal/apps/openflare/config_version"
	ofgeoip "github.com/Rain-kl/Wavelet/internal/apps/openflare/geoip"
	"github.com/Rain-kl/Wavelet/internal/apps/openflare/logwriter"
	"github.com/Rain-kl/Wavelet/internal/apps/openflare/netintel"
	"github.com/Rain-kl/Wavelet/internal/apps/openflare/netquality"
	"github.com/Rain-kl/Wavelet/internal/apps/openflare/nettools"
	"github.com/Rain-kl/Wavelet/internal/apps/openflare/ping"
	"github.com/Rain-kl/Wavelet/internal/apps/openflare/qualityapi"
	"github.com/Rain-kl/Wavelet/internal/apps/openflare/smartdns"
	"github.com/Rain-kl/Wavelet/internal/apps/openflare/websocket"
	"github.com/Rain-kl/Wavelet/internal/infra/config"
	"github.com/Rain-kl/Wavelet/internal/platform/lifecycle"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"github.com/Rain-kl/Wavelet/pkg/cache/ram"
	"github.com/Rain-kl/Wavelet/pkg/logger"
)

func preheatConfigCache(ctx context.Context) {
	if err := ram.Refresh(ctx, repository.ConfigCacheType, "", repository.ConfigLoader{}); err != nil {
		logger.ErrorF(ctx, "[Bootstrap] preheating cache type %s failed: %v", repository.ConfigCacheType, err)
	}
}

func initSharedSubsystems(ctx context.Context) {
	if err := ofgeoip.EnsureRuntimeProvider(ctx); err != nil {
		logger.ErrorF(ctx, "[Bootstrap] init GeoIP provider failed: %v", err)
	}
	if err := netintel.Init(ctx); err != nil {
		logger.ErrorF(ctx, "[Bootstrap] init NetIntel manager failed: %v", err)
	}
	qualityapi.RegisterDefault(netquality.NewQualityProvider())
	if err := admin_push.SyncEvents(ctx); err != nil {
		logger.ErrorF(ctx, "[Bootstrap] sync push events failed: %v", err)
	}
}

func initAPISubsystems(ctx context.Context) {
	if err := repository.ImportLegacyOFCPolicy(ctx, config.Config.OFCPolicy); err != nil {
		logger.ErrorF(ctx, "[Bootstrap] import legacy OFC policy: %v", err)
	}
	websocket.SetPingResultHandler(ping.RecordResult)
	websocket.SetPingScheduleReloadHandler(ping.ReloadSchedule)
	websocket.SetNetProbeResultHandler(nettools.HandleNetProbeResult)
	websocket.StartConfigChangeListener(ctx)
	websocket.StartRuntimeLogRelay(ctx)
	lifecycle.OnBeginShutdown(websocket.StopRuntimeLogStreams)
	lifecycle.OnShutdown("live edge snapshot", config_version.StartRefreshLoop(ctx))
	logwriter.Init(ctx)
	netquality.StartPassiveCollector(ctx)
	smartdns.StartSnapshotLoop(ctx)
	smartdns.StartEmbeddedRunner(ctx)
	admin_status.RegisterBatchWriterStatsProvider(logwriter.WriterStats)
	ping.StartScheduler(ctx)
}
