// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package bootstrap

import (
	"context"

	admin_push "github.com/Rain-kl/OpenFlare/internal/apps/admin/push"
	admin_status "github.com/Rain-kl/OpenFlare/internal/apps/admin/status"
	"github.com/Rain-kl/OpenFlare/internal/apps/cap"
	"github.com/Rain-kl/OpenFlare/internal/apps/health"
	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	ofgeoip "github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/logwriter"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netquality"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/nettools"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/node"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/ping"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/qualityapi"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/smartdns"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/platform/lifecycle"
	"github.com/Rain-kl/OpenFlare/pkg/cache/ram"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

func preheatConfigCache(ctx context.Context) {
	if err := ram.Refresh(ctx, settings.ConfigCacheType, "", settings.ConfigLoader{}); err != nil {
		logger.ErrorF(ctx, "[Bootstrap] preheating cache type %s failed: %v", settings.ConfigCacheType, err)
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
	lifecycle.OnShutdownPhase("cache invalidation listeners", lifecycle.PhaseInfra, func(context.Context) error {
		settings.StopSystemConfigCacheListener()
		cap.StopRuntimeSettingsListener()
		upload.StopUploadMetaCacheListener()
		upload.StopAccessCacheListener()
		objectstore.StopPubSubListener()
		identity.StopAuthSourceCacheListener()
		oauth.StopOauthCacheListener()
		return nil
	})
}

func initAPISubsystems(ctx context.Context) {
	websocket.SetPingResultHandler(ping.RecordResult)
	websocket.SetPingScheduleReloadHandler(ping.ReloadSchedule)
	websocket.SetNetProbeResultHandler(nettools.HandleNetProbeResult)
	websocket.StartConfigChangeListener(ctx)
	websocket.StartRuntimeLogRelay(ctx)
	lifecycle.OnBeginShutdown(websocket.StopRuntimeLogStreams)
	lifecycle.OnShutdown("live edge snapshot", publication.StartRefreshLoop(ctx))
	lifecycle.OnShutdown("node connections", node.StartConnectionMonitor(ctx))
	lifecycle.OnShutdown("node observability alerts", node.StartObservabilityAlertMonitor(ctx))
	logwriter.Init(ctx)
	lifecycle.OnShutdown("node capacity hours", logwriter.StartCapacityHours(ctx))
	lifecycle.OnShutdownPhase("netquality passive collector", lifecycle.PhaseFlush, netquality.StopPassiveCollector)
	lifecycle.OnShutdown("openflare analytics", logwriter.Stop)
	if settings.IsNetworkQualityEnabled(ctx) {
		netquality.StartPassiveCollector(ctx)
	}
	lifecycle.OnShutdown("smartdns snapshot loop", smartdns.StartSnapshotLoop(ctx))
	smartdns.WarnIfMisconfigured(ctx)
	admin_status.RegisterBatchWriterStatsProvider(logwriter.WriterStats)
	health.RegisterBatchWriterStatsProvider(logwriter.WriterStats)
	ping.StartScheduler(ctx)
}
