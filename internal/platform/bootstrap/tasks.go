// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package bootstrap

import (
	admin_push "github.com/Rain-kl/OpenFlare/internal/apps/admin/push"
	admin_status "github.com/Rain-kl/OpenFlare/internal/apps/admin/status"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/automation"
	cf "github.com/Rain-kl/OpenFlare/internal/apps/openflare/cloudflare"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netquality"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tasks"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tls"
	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	"github.com/Rain-kl/OpenFlare/internal/apps/user"
	cpcompute "github.com/Rain-kl/OpenFlare/internal/controlplane/compute"
	dnsaccount "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/account"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages"
)

// registerBuiltInTasks delegates task handler and metadata registration to each module.
func registerBuiltInTasks() {
	upload.RegisterRetiredPackageCleaner("compute", cpcompute.CleanupObsoletePackages)
	registrars := []func(){
		upload.RegisterTasks,
		automation.RegisterTasks,
		user.RegisterTasks,
		admin_push.RegisterTasks,
		admin_status.RegisterTasks,
		tasks.RegisterTasks,
		cf.RegisterTasks,
		dnsaccount.RegisterTasks,
		pages.RegisterTasks,
		tls.RegisterTasks,
		netintel.RegisterTasks,
		netquality.RegisterTasks,
	}
	for _, register := range registrars {
		register()
	}
}
