// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package netintel manages runtime loading, hot reload, synchronization, and queries
// for OpenFlare's network intelligence databases (GeoIP/ASN MMDB, bgp.tools, optional CAIDA).
package netintel

import (
	"context"
	"io/fs"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"

	geodata "github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip/data"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/platform/lifecycle"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	pkgnetintel "github.com/Rain-kl/OpenFlare/pkg/netintel"
	"github.com/google/uuid"
)

const (
	defaultDataDir      = "data/netintel"
	reloadPubSubChannel = "netintel:reloaded"
	pubsubActionReload  = "reload"
	pubsubActionUnload  = "unload"
	genSaltShiftBits    = 32
)

var (
	managerMu      sync.RWMutex
	defaultManager = pkgnetintel.NewManager()
	managerSalt    atomic.Uint64
	initOnce       sync.Once
	reloadSubOnce  sync.Once
	instancePubID  = uuid.NewString()
	lastInitErr    error
)

func currentManager() *pkgnetintel.Manager {
	managerMu.RLock()
	mgr := defaultManager
	managerMu.RUnlock()
	if mgr != nil {
		return mgr
	}
	return pkgnetintel.NewManager()
}

// SetManagerForTest swaps the active NetIntel manager for tests and returns a restore callback.
func SetManagerForTest(mgr *pkgnetintel.Manager) func() {
	managerMu.Lock()
	previous := defaultManager
	if mgr == nil {
		defaultManager = pkgnetintel.NewManager()
	} else {
		defaultManager = mgr
	}
	managerSalt.Add(1)
	managerMu.Unlock()
	return func() {
		managerMu.Lock()
		defaultManager = previous
		managerSalt.Add(1)
		managerMu.Unlock()
	}
}

// Generation returns a monotonic version reflecting both manager swaps and snapshot reloads.
func Generation() uint64 {
	return (managerSalt.Load() << genSaltShiftBits) | uint64(uint32(currentManager().Generation())) //nolint:gosec // low 32 bits suffice for monotonic epoch
}

func resolveDataDir(ctx context.Context) string {
	cfg, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyNetIntelDataDir)
	if err == nil && strings.TrimSpace(cfg.Value) != "" {
		return strings.TrimSpace(cfg.Value)
	}
	return defaultDataDir
}

func readFallbackCountryMMDB() []byte {
	raw, err := fs.ReadFile(geodata.FS, geodata.DefaultMMDBName)
	if err != nil {
		return nil
	}
	return raw
}

// Init loads NetIntel databases from the configured directory (with embedded GeoIP fallback)
// when network quality analysis is enabled, and subscribes to Redis hot-reload notifications across replicas.
func Init(ctx context.Context) error {
	initOnce.Do(func() {
		startReloadSubscriber(ctx)
		if !settings.IsNetworkQualityEnabled(ctx) {
			logger.InfoF(ctx, "[NetIntel] skipped initial dataset load because network quality analysis is disabled")
			return
		}
		dir := resolveDataDir(ctx)
		if _, err := currentManager().LoadFromDirLazyChanged(dir, readFallbackCountryMMDB); err != nil {
			lastInitErr = err
			logger.WarnF(ctx, "[NetIntel] initial load from %q failed: %v", dir, err)
		} else {
			logger.InfoF(ctx, "[NetIntel] loaded datasets from %q (%d entries tracked)", dir, len(Statuses()))
		}
	})
	return lastInitErr
}

// Reload incrementally reloads changed NetIntel databases from disk and broadcasts updates over Redis.
// When network quality analysis is disabled, it unloads any in-memory datasets instead.
func Reload(ctx context.Context) error {
	if !settings.IsNetworkQualityEnabled(ctx) {
		Unload(ctx)
		return nil
	}
	changed, err := reloadLocal(ctx, resolveDataDir(ctx))
	if err != nil {
		return err
	}
	if changed {
		publishReloadNotification(ctx, pubsubActionReload)
	}
	return nil
}

// Unload drops any loaded in-memory NetIntel datasets locally and broadcasts unload to controller replicas.
func Unload(ctx context.Context) {
	unloadLocal(ctx)
	publishReloadNotification(ctx, pubsubActionUnload)
}

func unloadLocal(ctx context.Context) {
	if currentManager().Unload() {
		debug.FreeOSMemory()
		logger.InfoF(ctx, "[NetIntel] unloaded datasets and released memory")
	}
}

func publishReloadNotification(ctx context.Context, action string) {
	if db.Redis == nil {
		return
	}
	payload := instancePubID + ":" + action
	if err := db.Redis.Publish(ctx, db.PrefixedKey(reloadPubSubChannel), payload).Err(); err != nil {
		logger.WarnF(ctx, "[NetIntel] failed to publish %s notification: %v", action, err)
	}
}

// ReloadFromDir reloads datasets from an explicit directory without broadcasting over Redis.
func ReloadFromDir(ctx context.Context, dir string) error {
	_, err := reloadLocal(ctx, dir)
	return err
}

func reloadLocal(ctx context.Context, dir string) (bool, error) {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		cleanDir = defaultDataDir
	}
	changed, err := currentManager().LoadFromDirLazyChanged(cleanDir, readFallbackCountryMMDB)
	if err != nil {
		logger.WarnF(ctx, "[NetIntel] reload from %q failed: %v", cleanDir, err)
		return false, err
	}
	if changed {
		logger.InfoF(ctx, "[NetIntel] reloaded datasets from %q", cleanDir)
	}
	return changed, nil
}

func startReloadSubscriber(ctx context.Context) {
	client := db.Redis
	if client == nil {
		return
	}
	reloadSubOnce.Do(func() {
		subCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		channel := db.PrefixedKey(reloadPubSubChannel)
		sub := client.Subscribe(subCtx, channel)
		lifecycle.OnShutdownPhase("netintel dataset reload subscriber", lifecycle.PhaseInfra, func(context.Context) error {
			cancel()
			return sub.Close()
		})
		go func() {
			defer func() {
				if r := recover(); r != nil {
					logger.ErrorF(subCtx, "[NetIntel] reload subscriber panic recovered: %v", r)
				}
			}()
			for msg := range sub.Channel() {
				sender, action, hasAction := strings.Cut(strings.TrimSpace(msg.Payload), ":")
				if sender == instancePubID {
					continue
				}
				if hasAction && action == pubsubActionUnload {
					unloadLocal(subCtx)
					continue
				}
				if !settings.IsNetworkQualityEnabled(subCtx) {
					unloadLocal(subCtx)
					continue
				}
				_, _ = reloadLocal(subCtx, resolveDataDir(subCtx))
			}
		}()
	})
}

// LookupIP resolves geolocation, ASN, tags, and BGP routing prefix metadata for rawIP.
func LookupIP(rawIP string) *pkgnetintel.IPLookupResult {
	return currentManager().LookupIP(rawIP)
}

// LookupASN returns metadata and prefix counts for asn.
func LookupASN(asn uint32) *pkgnetintel.ASNInfo {
	return currentManager().LookupASN(asn)
}

// ListASNPrefixes returns paginated prefixes announced by asn.
func ListASNPrefixes(asn uint32, family string, page, pageSize int) ([]pkgnetintel.PrefixRecord, int) {
	return currentManager().ListASNPrefixes(asn, family, page, pageSize)
}

// LookupASNeighbors returns CAIDA-derived neighbor relationships enriched with bgp.tools metadata.
func LookupASNeighbors(asn uint32, limit int) []pkgnetintel.ASRelation {
	return currentManager().LookupASNeighbors(asn, limit)
}

// EstimateASPath computes a shortest AS hop path merging observed traceroute edges and CAIDA relationships.
func EstimateASPath(srcASN, dstASN uint32, observedAdj map[uint32][]uint32) (int, []uint32, bool) {
	return currentManager().EstimateASPath(srcASN, dstASN, observedAdj)
}

// LookupASUpstreamPaths extracts bounded CAIDA upstream paths from originASN toward Tier 1 ISPs.
func LookupASUpstreamPaths(originASN uint32, maxDepth, maxDirect int) [][]uint32 {
	return currentManager().LookupASUpstreamPaths(originASN, maxDepth, maxDirect)
}

// ExtractASUpstreamProfile returns direct providers, Tier-1 reachability, neighbors, and class/tag metadata for asn.
func ExtractASUpstreamProfile(asn uint32) pkgnetintel.ASUpstreamProfile {
	return currentManager().ExtractASUpstreamProfile(asn)
}

// Statuses returns status metadata for every tracked dataset file.
func Statuses() []pkgnetintel.DatasetFileStatus {
	return currentManager().Statuses()
}

// DataDir returns the currently loaded NetIntel directory path.
func DataDir() string {
	return currentManager().DataDir()
}

// EnrichNodeASN populates ASN and ASNOrg on node using the active NetIntel databases.
// Returns true when either field changed.
func EnrichNodeASN(node *cpnode.OpenFlareNode) bool {
	if node == nil {
		return false
	}
	ip := strings.TrimSpace(node.IP)
	if ip == "" {
		return false
	}
	res := LookupIP(ip)
	if res == nil || res.ASN == 0 {
		return false
	}
	org := strings.TrimSpace(res.ASNName)
	if node.ASN == res.ASN && strings.TrimSpace(node.ASNOrg) == org {
		return false
	}
	node.ASN = res.ASN
	node.ASNOrg = org
	return true
}
