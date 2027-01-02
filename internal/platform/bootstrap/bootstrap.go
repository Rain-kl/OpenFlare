// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package bootstrap wires cross-module integrations and process-level subsystem initialization.
// All registrations use sync.Once so entry points can call them safely without import-order side effects.
package bootstrap

import (
	"context"
	"sync"

	admin_push "github.com/Rain-kl/OpenFlare/internal/apps/admin/push"
	"github.com/Rain-kl/OpenFlare/internal/apps/admin/push/custom_events"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/agent"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/automation"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netquality"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/ping"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/smartdns"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/platform/lifecycle"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

// Options selects role-specific runtime bootstrap steps for the current process.
type Options struct {
	// API enables HTTP-only subsystems such as the ClickHouse access-log writer.
	API bool
}

var (
	registerTasksOnce               sync.Once
	registerUpgradeStepsOnce        sync.Once
	registerPushDomainEventsOnce    sync.Once
	registerSecurityDomainEventOnce sync.Once
	registerTaskListenersOnce       sync.Once
	registerTunnelDomainEventsOnce  sync.Once
	initRuntimeOnce                 sync.Once
)

// RegisterTasks registers all built-in task handlers and metadata.
func RegisterTasks() {
	registerTasksOnce.Do(registerBuiltInTasks)
}

// RegisterUpgradeSteps registers built-in version upgrade hooks.
func RegisterUpgradeSteps() {
	registerUpgradeStepsOnce.Do(registerBuiltInUpgradeSteps)
}

// RegisterPushDomainEvents wires push notification handlers for domain events.
func RegisterPushDomainEvents() {
	registerPushDomainEventsOnce.Do(func() {
		custom_events.Register()
	})
}

// RegisterSecurityDomainEvents wires node security and SmartDNS runtime notifications.
func RegisterSecurityDomainEvents() {
	registerSecurityDomainEventOnce.Do(func() {
		listener.OnNodeTokenRevoked(func(_ context.Context, event listener.NodeTokenRevoked) {
			agent.InvalidateAccessTokenCache(event.OldToken)
			agent.InvalidateNodeAccessTokenCache(event.NodeID)
		})
		listener.OnSmartDNSSnapshotDirty(func(ctx context.Context, _ listener.SmartDNSSnapshotDirty) {
			smartdns.NotifySnapshotDirty(ctx)
		})
		listener.OnDNSSnapshotPublished(func(ctx context.Context, _ listener.DNSSnapshotPublished) {
			websocket.NotifyDNSSnapshotChanged(ctx)
		})
		listener.OnAgentConfigChanged(func(ctx context.Context, _ listener.AgentConfigChanged) {
			websocket.NotifyAgentConfigChanged(ctx)
		})
		listener.OnEdgeCachePurgeRequested(func(ctx context.Context, event listener.EdgeCachePurgeRequested) {
			websocket.BroadcastCachePurge(ctx, event.Command)
		})
		listener.OnDNSInstanceDisconnected(func(ctx context.Context, event listener.DNSInstanceDisconnected) {
			websocket.DisconnectDNSInstance(ctx, event.InstanceID, event.Reason)
		})
		listener.OnNodeRegistered(func(ctx context.Context, event listener.NodeRegistered) {
			ping.AttachNewNode(ctx, event.NodeID)
		})
		listener.OnNodeDeleted(func(ctx context.Context, event listener.NodeDeleted) {
			ping.DetachDeletedNode(ctx, event.NodeID)
		})
		listener.OnUserDeleted(func(ctx context.Context, event listener.UserDeleted) {
			if err := automation.RevokeUserGrants(ctx, event.UserID); err != nil {
				logger.WarnF(ctx, "[Bootstrap] revoke automation grants for deleted user %d failed: %v", event.UserID, err)
			}
		})
		listener.OnNetworkQualityToggled(func(ctx context.Context, event listener.NetworkQualityToggled) {
			if event.Enabled {
				if err := netintel.Reload(ctx); err != nil {
					logger.WarnF(ctx, "[Bootstrap] reload NetIntel on enable failed: %v", err)
				}
				netquality.StartPassiveCollector(ctx)
			} else {
				netintel.Unload(ctx)
				netquality.ReleaseMemory()
			}
			smartdns.NotifySnapshotDirty(ctx)
		})
	})
}

// RegisterTunnelDomainEvents wires configuration commits to the node transports.
func RegisterTunnelDomainEvents() {
	registerTunnelDomainEventsOnce.Do(func() {
		listener.OnTunnelConfigurationChanged(func(ctx context.Context, event listener.TunnelConfigurationChanged) {
			websocket.NotifyTunnelChanged(ctx, event.TunnelID)
			if event.EdgeIngressChanged {
				websocket.NotifyAgentConfigChanged(ctx)
			}
		})
	})
}

// RegisterTaskListeners wires operational listeners to task framework hooks.
func RegisterTaskListeners() {
	registerTaskListenersOnce.Do(func() {
		admin_push.RegisterTaskListeners()
		registerInboxTaskListener()
	})
}

// RegisterAPI wires integrations required by the HTTP API process.
func RegisterAPI() {
	RegisterTasks()
	RegisterUpgradeSteps()
	RegisterPushDomainEvents()
	RegisterInboxForwardingListener()
	RegisterInboxNodeListeners()
	RegisterSecurityDomainEvents()
	RegisterTunnelDomainEvents()
}

// RegisterWorker wires integrations required by the task worker process.
func RegisterWorker() {
	RegisterTasks()
	RegisterUpgradeSteps()
	RegisterInboxForwardingListener()
	RegisterTaskListeners()
}

// RegisterScheduler wires integrations required by the task scheduler process.
func RegisterScheduler() {
	RegisterTasks()
	RegisterUpgradeSteps()
}

// RegisterAll wires integrations for fused mode (API + Worker + Scheduler).
func RegisterAll() {
	RegisterTasks()
	RegisterUpgradeSteps()
	RegisterPushDomainEvents()
	RegisterInboxForwardingListener()
	RegisterInboxNodeListeners()
	RegisterSecurityDomainEvents()
	RegisterTunnelDomainEvents()
	RegisterTaskListeners()
}

// Init runs shared runtime bootstrap exactly once per process.
// Call from cmd entry points after wiring registration and database migration, not from router.
func Init(ctx context.Context, opts Options) {
	initRuntimeOnce.Do(func() {
		task.InitClient()
		lifecycle.OnShutdown("task_client", func(context.Context) error {
			return task.CloseClient()
		})
		initLogDatabase(ctx)
		preheatConfigCache(ctx)
		initSharedSubsystems(ctx)
		if opts.API {
			initAPISubsystems(ctx)
		}
	})
}

// Stop stops all batch writers and background resources.
func Stop(ctx context.Context) {
	lifecycle.Stop(ctx)
}

// ResetInitRuntimeOnceForTest clears initRuntimeOnce so Init can run again in unit tests.
func ResetInitRuntimeOnceForTest() {
	initRuntimeOnce = sync.Once{}
}
