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
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	infrasettings "github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/platform/lifecycle"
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
