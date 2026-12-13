// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package edgeconfig transports the shared business snapshot and its assets to edge nodes.
package edgeconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

const (
	// ContractVersion is the Edge configuration contract supported by this controller.
	ContractVersion               = 4
	pingoraBaseCapability         = "tls-sni-h2-v1"
	pingoraPolicyCapability       = "policy-runtime-v1"
	pingoraSnapshotCapability     = "shared-snapshot-v1"
	pingoraMemoryKeysCapability   = "tls-memory-keys-v1"
	pingoraWAFWhitelistCapability = "waf-request-whitelist-v1"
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
		ServiceWorkerScript:      byPath["sw/sw.js"],
		ServiceWorkerOfflineHTML: byPath["sw/offline.html"],
	}
	if snapshot.Settings.OriginErrorPageEnabled && assets.OriginErrorHTML == "" {
		return Assets{}, fmt.Errorf("missing published origin error page asset")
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

// SiteIndex contains only the routing and Pages identities, never the full
// configuration, its secrets or the contents of the matching requests.
type SiteIndex struct {
	PagesProjects map[uint]struct{}
	routes        map[string]uint64
}

// IndexPublishedSites compiles both lookups from a single immutable release.
func IndexPublishedSites(snapshotJSON string) (*SiteIndex, error) {
	var snapshot Document
	if err := json.Unmarshal([]byte(snapshotJSON), &snapshot); err != nil {
		return nil, err
	}
	index := &SiteIndex{PagesProjects: make(map[uint]struct{}), routes: make(map[string]uint64)}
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
