// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package edgeconfig transports the shared business snapshot and its assets to edge nodes.
package edgeconfig

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/automationcontract"
)

const (
	// ContractVersion is the Edge configuration contract supported by this controller.
	ContractVersion               = 4
	pingoraBaseCapability         = "tls-sni-h2-v1"
	pingoraPolicyCapability       = "policy-runtime-v1"
	pingoraSnapshotCapability     = "shared-snapshot-v1"
	pingoraMemoryKeysCapability   = "tls-memory-keys-v1"
	pingoraWAFWhitelistCapability = "waf-request-whitelist-v1"
	pingoraCacheScopeCapability   = "site-cache-scope-v1"
)

// Envelope carries the exact shared business snapshot and its immutable assets.
type Envelope struct {
	SchemaVersion        int             `json:"schema_version"`
	ContractVersion      int             `json:"contract_version"`
	RequiredCapabilities []string        `json:"required_capabilities"`
	Snapshot             json.RawMessage `json:"snapshot"`
	Assets               Assets          `json:"assets"`
}

// Assets contains resources captured with the shared snapshot.
type Assets struct {
	Certificates             map[string]CertificateAsset `json:"certificates"`
	StaticCacheExtensions    []string                    `json:"static_cache_extensions"`
	OriginErrorHTML          string                      `json:"origin_error_html,omitempty"`
	WAFBlockHTML             string                      `json:"waf_block_html,omitempty"`
	ServiceWorkerScript      string                      `json:"service_worker_script,omitempty"`
	ServiceWorkerOfflineHTML string                      `json:"service_worker_offline_html,omitempty"`
}

// CertificateAsset carries a published public certificate chain and its normalized SHA-256 digest.
// Private keys are never embedded in configuration snapshots.
type CertificateAsset struct {
	CertPEM    string `json:"cert_pem"`
	CertSHA256 string `json:"cert_sha256"`
}

// CertificatePEMDigest returns the SHA-256 hex digest of a normalized certificate PEM chain.
func CertificatePEMDigest(certPEM string) string {
	trimmed := strings.TrimSpace(certPEM)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed + "\n"))
	return hex.EncodeToString(sum[:])
}

// SiteOIDCOrigin restricts the browser redirects and Edge ticket exchange to one HTTPS origin.
func SiteOIDCOrigin(raw string) (string, error) {
	origin, err := automationcontract.HTTPOrigin(raw)
	if err != nil || !strings.HasPrefix(origin, "https://") || strings.ContainsAny(origin, ",#\\") {
		return "", fmt.Errorf("site OIDC requires an HTTPS server address without a path or credentials")
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" || strings.HasSuffix(parsed.Host, ":") {
		return "", fmt.Errorf("site OIDC requires an HTTPS server address without a path or credentials")
	}
	if portStr := parsed.Port(); portStr != "" {
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return "", fmt.Errorf("site OIDC requires an HTTPS server address without a path or credentials")
		}
	}
	for i := 0; i < len(origin); i++ {
		if origin[i] <= 0x20 || origin[i] >= 0x7f {
			return "", fmt.Errorf("site OIDC requires an HTTPS server address without a path or credentials")
		}
	}
	return origin, nil
}

// Encode encodes an immutable published snapshot for a node.
// Only public certificate chains are embedded; private keys are fetched separately in memory.
func Encode(snapshotJSON, supportFilesJSON string) (string, error) {
	raw := json.RawMessage(snapshotJSON)
	snapshot, files, err := decodeRelease(raw, supportFilesJSON)
	if err != nil {
		return "", err
	}
	assets, err := sharedEdgeAssets(snapshot, supportFilesByPath(files))
	if err != nil {
		return "", err
	}
	capabilities := []string{pingoraBaseCapability, pingoraPolicyCapability, pingoraSnapshotCapability, pingoraMemoryKeysCapability}
	if len(snapshot.WAF.RequestWhitelist) > 0 {
		capabilities = append(capabilities, pingoraWAFWhitelistCapability)
	}
	hasPerformance := false
	hasPerformanceV2 := false
	hasCacheScope := false
	hasCacheAdvanced := false
	hasOIDC := false
	for i := range snapshot.Routes {
		route := &snapshot.Routes[i]
		if !hasOIDC && route.SiteOIDCURL != "" {
			capabilities = append(capabilities, "site-oidc-v1")
			hasOIDC = true
		}
		if route.Enabled && !hasCacheAdvanced && HasCacheAdvancedFeatures(route.CacheEnabled, route.CacheAdvanced) {
			capabilities = append(capabilities, pingoraCacheAdvancedCapability)
			hasCacheAdvanced = true
		}
		if route.Enabled && route.CacheEnabled && !hasCacheScope {
			scope := NormalizeCacheShareScope(route.CacheShareScope)
			if scope == CacheShareScopePublicPaths || scope == CacheShareScopeEdgeProtected ||
				len(route.CachePublicPaths) > 0 || len(route.CacheExcludePaths) > 0 {
				capabilities = append(capabilities, pingoraCacheScopeCapability)
				hasCacheScope = true
			}
		}
		if len(route.Performance) == 0 || hasPerformanceV2 {
			continue
		}
		if !hasPerformance {
			capabilities = append(capabilities, "site-performance-v1")
			hasPerformance = true
		}
		var policy struct {
			Rules []json.RawMessage `json:"rules"`
		}
		if err := json.Unmarshal(route.Performance, &policy); err != nil {
			return "", err
		}
		if len(policy.Rules) > 0 {
			capabilities = append(capabilities, "site-performance-v2")
			hasPerformanceV2 = true
		}
	}
	data, err := json.Marshal(Envelope{
		SchemaVersion: 1, ContractVersion: ContractVersion,
		RequiredCapabilities: capabilities,
		Snapshot:             raw, Assets: assets,
	})
	return string(data), err
}

func decodeRelease(raw json.RawMessage, supportFilesJSON string) (*Document, []SupportFile, error) {
	var snapshot Document
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return nil, nil, fmt.Errorf("decode shared edge snapshot: %w", err)
	}
	var files []SupportFile
	if err := json.Unmarshal([]byte(supportFilesJSON), &files); err != nil {
		return nil, nil, fmt.Errorf("decode shared edge assets: %w", err)
	}
	return &snapshot, files, nil
}

func supportFilesByPath(files []SupportFile) map[string]string {
	byPath := make(map[string]string, len(files))
	for _, file := range files {
		byPath[file.Path] = file.Content
	}
	return byPath
}

func sharedEdgeAssets(snapshot *Document, byPath map[string]string) (Assets, error) {
	assets := Assets{
		Certificates:             make(map[string]CertificateAsset),
		StaticCacheExtensions:    snapshot.Settings.CacheStaticExtensions,
		OriginErrorHTML:          byPath[OriginErrorPageSupportPath],
		WAFBlockHTML:             byPath[WAFBlockPageSupportPath],
		ServiceWorkerScript:      byPath["sw/sw.js"],
		ServiceWorkerOfflineHTML: byPath["sw/offline.html"],
	}
	if snapshot.Settings.OriginErrorPageEnabled && assets.OriginErrorHTML == "" {
		return Assets{}, fmt.Errorf("missing published origin error page asset")
	}
	if snapshot.Settings.WAFBlockPageEnabled && assets.WAFBlockHTML == "" {
		return Assets{}, fmt.Errorf("missing published WAF block page asset")
	}
	if snapshot.Settings.SWOfflineEnabled && len(snapshot.Settings.SWOfflineDomains) > 0 &&
		(assets.ServiceWorkerScript == "" || assets.ServiceWorkerOfflineHTML == "") {
		return Assets{}, fmt.Errorf("missing published Service Worker assets")
	}
	for _, route := range snapshot.Routes {
		if !route.Enabled {
			continue
		}
		for _, certID := range route.DomainCertIDs {
			if certID == 0 {
				continue
			}
			id := strconv.FormatUint(uint64(certID), 10)
			if _, ok := assets.Certificates[id]; ok {
				continue
			}
			rawCert := strings.TrimSpace(byPath[id+".crt"])
			if rawCert == "" {
				return Assets{}, fmt.Errorf("missing published certificate asset %s", id)
			}
			cert := rawCert + "\n"
			assets.Certificates[id] = CertificateAsset{
				CertPEM:    cert,
				CertSHA256: CertificatePEMDigest(cert),
			}
		}
	}
	return assets, nil
}

// ActiveCertificateDigests returns certificate IDs and public PEM SHA-256 digests
// referenced by enabled HTTPS routes in a published release.
func ActiveCertificateDigests(snapshotJSON, supportFilesJSON string) (map[uint]string, error) {
	snapshot, files, err := decodeRelease(json.RawMessage(snapshotJSON), supportFilesJSON)
	if err != nil {
		return nil, err
	}
	byPath := supportFilesByPath(files)
	digests := make(map[uint]string)
	for _, route := range snapshot.Routes {
		if !route.Enabled || !route.EnableHTTPS {
			continue
		}
		for _, certID := range route.DomainCertIDs {
			if certID == 0 {
				continue
			}
			if _, ok := digests[certID]; ok {
				continue
			}
			id := strconv.FormatUint(uint64(certID), 10)
			digest := CertificatePEMDigest(byPath[id+".crt"])
			if digest == "" {
				return nil, fmt.Errorf("missing published certificate asset %s", id)
			}
			digests[certID] = digest
		}
	}
	return digests, nil
}

// SiteIndex contains only routing, Pages and WAF identities, never the full
// configuration, its secrets or the contents of the matching requests.
type SiteIndex struct {
	PagesProjects map[uint]struct{}
	routes        map[string]uint64
	wafGroupIDs   []uint
	wafGroupErr   error
}

// IndexPublishedSites compiles resource lookups from a single immutable release.
func IndexPublishedSites(snapshotJSON string) (*SiteIndex, error) {
	var snapshot Document
	if err := json.Unmarshal([]byte(snapshotJSON), &snapshot); err != nil {
		return nil, err
	}
	index := &SiteIndex{PagesProjects: make(map[uint]struct{}), routes: make(map[string]uint64)}
	// A malformed IP match must fail IP group delivery without disabling
	// independent Pages and access-log lookups for the same release.
	index.wafGroupIDs, index.wafGroupErr = referencedIPGroups(snapshot.WAF.RuleGroups)
	for _, route := range snapshot.Routes {
		if !route.Enabled {
			continue
		}
		if route.PagesDeployment != nil && route.PagesDeployment.ProjectID != 0 {
			index.PagesProjects[route.PagesDeployment.ProjectID] = struct{}{}
		}
		for _, domain := range route.Domains {
			key := siteHost(domain)
			if key == "" {
				continue
			}
			id := uint64(route.ID)
			if previous, exists := index.routes[key]; exists && previous != id {
				// Ambiguity must not pick an owner by array order, nor fall
				// through to a less specific wildcard.
				id = 0
			}
			index.routes[key] = id
		}
	}
	return index, nil
}

// RouteID follows the Edge exact and one-label wildcard precedence.
// Zero covers unclaimed, ambiguous and malformed names.
func (index *SiteIndex) RouteID(host string) uint64 {
	key := siteHost(host)
	if key == "" || strings.ContainsAny(key, "*:/") || strings.Contains(key, "..") {
		return 0
	}
	if id, found := index.routes[key]; found {
		return id
	}
	label, suffix, found := strings.Cut(key, ".")
	if !found || label == "" || suffix == "" {
		return 0
	}
	return index.routes["*."+suffix]
}

func siteHost(host string) string {
	host = strings.TrimRight(strings.TrimSpace(host), ".")
	for i := range len(host) {
		if host[i] <= ' ' || host[i] >= 0x7f {
			return ""
		}
	}
	return strings.ToLower(host)
}

// WAFIPGroupIDs returns the immutable references, not the mutable membership.
func (index *SiteIndex) WAFIPGroupIDs() ([]uint, error) {
	return slices.Clone(index.wafGroupIDs), index.wafGroupErr
}

func referencedIPGroups(groups []WAFRuleGroup) ([]uint, error) {
	ids := make(map[uint]struct{})
	add := func(values []uint) {
		for _, id := range values {
			if id != 0 {
				ids[id] = struct{}{}
			}
		}
	}
	for _, group := range groups {
		// Active releases may still contain flattened references during an upgrade.
		add(group.IPWhitelistGroups)
		add(group.IPBlacklistGroups)
		for nodeID, node := range group.Graph.Nodes {
			if node.Type != "ip_match" {
				continue
			}
			var config struct {
				IPs        []string `json:"ips"`
				CIDRs      []string `json:"cidrs"`
				IPGroupIDs []uint   `json:"ip_group_ids"`
			}
			decoder := json.NewDecoder(bytes.NewReader(node.Config))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&config); err != nil {
				return nil, fmt.Errorf("invalid IP match configuration in active WAF rule %d, node %s: %w", group.ID, nodeID, err)
			}
			add(config.IPGroupIDs)
		}
	}
	return slices.Sorted(maps.Keys(ids)), nil
}
