// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"context"
	"net"
	"strconv"
	"strings"
	"time"

	ofgeoip "github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/netintel"
	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	infrasettings "github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/platform/lifecycle"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	defaultSnapshotIntervalSec = 10
	minSnapshotIntervalSec     = 3
	maxSnapshotIntervalSec     = 300
)

var defaultSnapshotManager = publication.NewDNSSnapshotManager(snapshotSettings, lookupNodeCountry)

// NotifySnapshotDirty triggers publication after SmartDNS data or configuration changes.
func NotifySnapshotDirty(_ context.Context) {
	defaultSnapshotManager.NotifyDirty()
}

// StartSnapshotLoop starts SmartDNS publication for this controller.
func StartSnapshotLoop(ctx context.Context) lifecycle.ShutdownFunc {
	return defaultSnapshotManager.Start(ctx, readSnapshotInterval)
}

const legacyEmbeddedMode = "embedded"

// WarnIfMisconfigured logs actionable warnings when SmartDNS is enabled after
// embedded DNS retirement without standalone openflare-dns instances.
func WarnIfMisconfigured(ctx context.Context) {
	settings := readSmartDNSSettingsMap(ctx)
	if !settings.Enabled {
		return
	}
	instances, err := cpdns.ListInstances(ctx)
	if err != nil {
		logger.WarnF(ctx, "[SmartDNS] startup configuration check failed: %v", err)
		return
	}
	for _, msg := range startupWarnings(settings, instances) {
		logger.WarnF(ctx, "[SmartDNS] %s", msg)
	}
}

func startupWarnings(settings SettingsView, instances []cpdns.InstanceView) []string {
	if !settings.Enabled {
		return nil
	}
	var standalone, legacyEmbedded int
	for i := range instances {
		switch instances[i].Mode {
		case model.DNSInstanceModeStandalone:
			standalone++
		case legacyEmbeddedMode:
			legacyEmbedded++
		}
	}
	var warnings []string
	if legacyEmbedded > 0 {
		warnings = append(warnings, "embedded SmartDNS has been retired and is no longer started by openflare-server; found "+strconv.Itoa(legacyEmbedded)+" legacy embedded instance record(s); deploy standalone openflare-dns to serve port 53 and remove legacy records from the console")
	}
	if settings.DelegationDomain != "" && standalone == 0 {
		warnings = append(warnings, "smartdns_enabled is true and delegation_domain is configured ("+settings.DelegationDomain+"), but no standalone openflare-dns instance is registered; authoritative DNS queries will not be answered until standalone openflare-dns is deployed")
	}
	return warnings
}

func snapshotSettings(ctx context.Context) publication.DNSSnapshotSettings {
	settings := readSmartDNSSettingsMap(ctx)
	return publication.DNSSnapshotSettings{
		DelegationDomain: settings.DelegationDomain, NSHosts: settings.NSHosts, DefaultTTL: settings.DefaultTTL,
	}
}

func readSnapshotInterval(ctx context.Context) time.Duration {
	cfg, err := infrasettings.GetSystemConfigByKey(ctx, model.ConfigKeySmartDNSSnapshotIntervalSeconds)
	if err != nil {
		return defaultSnapshotIntervalSec * time.Second
	}
	sec, convErr := strconv.Atoi(strings.TrimSpace(cfg.Value))
	if convErr != nil {
		return defaultSnapshotIntervalSec * time.Second
	}
	if sec < minSnapshotIntervalSec {
		sec = minSnapshotIntervalSec
	}
	if sec > maxSnapshotIntervalSec {
		sec = maxSnapshotIntervalSec
	}
	return time.Duration(sec) * time.Second
}

func lookupNodeCountry(ip string) string {
	trimmed := strings.TrimSpace(ip)
	if trimmed == "" {
		return ""
	}
	if lookup := netintel.LookupIP(trimmed); lookup != nil && strings.TrimSpace(lookup.CountryISO) != "" {
		return lookup.CountryISO
	}
	if parsed := net.ParseIP(trimmed); parsed != nil {
		if info, err := ofgeoip.GeoInfoFromIP(parsed); err == nil && info != nil {
			return strings.ToUpper(strings.TrimSpace(info.ISOCode))
		}
	}
	return ""
}
