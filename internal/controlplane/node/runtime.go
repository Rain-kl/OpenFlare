// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package node

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/listener"
)

// RuntimeState is the normalized runtime data from an authenticated node report.
type RuntimeState struct {
	Status                    string
	OpenrestyStatus           string
	Name                      string
	IP                        string
	ASN                       uint32
	ASNOrg                    string
	GeoName                   string
	GeoSource                 string
	Version                   string
	ExtVersion                string
	Engine                    string
	ContractVersion           int
	CapabilitiesJSON          string
	HostFingerprint           string
	ComputeInvokeSocket       string
	OFCPeerPort               uint16
	TunnelIngressLivePort     uint16
	OFCPeerCertificate        string
	OFCPeerLinksJSON          string
	OFCPeerLinksAt            *time.Time
	OpenrestyMessage          string
	OpenrestyConnections      int64
	CurrentVersion            string
	LastError                 string
	UpdateRequested           bool
	UpdateChannel             string
	UpdateTag                 string
	RestartOpenrestyRequested bool
	GeoLatitude               *float64
	GeoLongitude              *float64
	LastSeenAt                *time.Time
	ComputeCapacityJSON       string
	ComputeCapacityAt         *time.Time
}

// PreviousRuntime contains the persisted state replaced by the current report.
type PreviousRuntime struct {
	Status          string
	OpenrestyStatus string
	LastSeenAt      *time.Time
}

// SaveRuntime records an authenticated runtime report and returns the state it replaced.
func SaveRuntime(ctx context.Context, id uint, accessToken string, previous, current RuntimeState) (PreviousRuntime, error) {
	row, err := store.SaveRuntime(ctx, id, accessToken, previous.Engine, previous.Status, previous.OpenrestyStatus, previous.LastSeenAt,
		collectHeartbeatChanges(previous, current))
	if err != nil {
		return PreviousRuntime{}, err
	}
	return PreviousRuntime{Status: row.Status, OpenrestyStatus: row.OpenrestyStatus, LastSeenAt: row.LastSeenAt}, nil
}

// ExpireConnections claims expired nodes and publishes connection transitions.
func ExpireConnections(ctx context.Context, now time.Time) error {
	nodes, err := store.MarkExpiredOffline(ctx, now)
	if err != nil {
		return err
	}
	for i := range nodes {
		listener.EmitNodeConnectionChanged(ctx, &nodes[i], "online", "offline", now)
	}
	return nil
}

func collectHeartbeatChanges(previous, current RuntimeState) map[string]any {
	changes := map[string]any{"status": current.Status, "openresty_status": current.OpenrestyStatus}
	appendIfChanged := func(key string, before any, after any) {
		if before != after {
			changes[key] = after
		}
	}
	appendIfChanged("name", previous.Name, current.Name)
	appendIfChanged("ip", previous.IP, current.IP)
	appendIfChanged("asn", previous.ASN, current.ASN)
	appendIfChanged("asn_org", previous.ASNOrg, current.ASNOrg)
	appendIfChanged("geo_name", previous.GeoName, current.GeoName)
	appendIfChanged("geo_source", previous.GeoSource, current.GeoSource)
	appendIfChanged("version", previous.Version, current.Version)
	appendIfChanged("ext_version", previous.ExtVersion, current.ExtVersion)
	appendIfChanged("engine", previous.Engine, current.Engine)
	appendIfChanged("contract_version", previous.ContractVersion, current.ContractVersion)
	appendIfChanged("capabilities_json", previous.CapabilitiesJSON, current.CapabilitiesJSON)
	appendIfChanged("host_fingerprint", previous.HostFingerprint, current.HostFingerprint)
	appendIfChanged("compute_invoke_socket", previous.ComputeInvokeSocket, current.ComputeInvokeSocket)
	appendIfChanged("ofc_peer_port", previous.OFCPeerPort, current.OFCPeerPort)
	appendIfChanged("tunnel_ingress_live_port", previous.TunnelIngressLivePort, current.TunnelIngressLivePort)
	appendIfChanged("ofc_peer_certificate", previous.OFCPeerCertificate, current.OFCPeerCertificate)
	appendIfChanged("ofc_peer_links_json", previous.OFCPeerLinksJSON, current.OFCPeerLinksJSON)
	if !lastSeenAtEqual(previous.OFCPeerLinksAt, current.OFCPeerLinksAt) {
		changes["ofc_peer_links_at"] = current.OFCPeerLinksAt
	}
	appendIfChanged("openresty_message", previous.OpenrestyMessage, current.OpenrestyMessage)
	appendIfChanged("openresty_connections", previous.OpenrestyConnections, current.OpenrestyConnections)
	appendIfChanged("current_version", previous.CurrentVersion, current.CurrentVersion)
	appendIfChanged("last_error", previous.LastError, current.LastError)
	appendIfChanged("update_requested", previous.UpdateRequested, current.UpdateRequested)
	appendIfChanged("update_channel", previous.UpdateChannel, current.UpdateChannel)
	appendIfChanged("update_tag", previous.UpdateTag, current.UpdateTag)
	appendIfChanged("restart_openresty_requested", previous.RestartOpenrestyRequested, current.RestartOpenrestyRequested)
	if !coordinatesEqual(previous.GeoLatitude, current.GeoLatitude) {
		changes["geo_latitude"] = current.GeoLatitude
	}
	if !coordinatesEqual(previous.GeoLongitude, current.GeoLongitude) {
		changes["geo_longitude"] = current.GeoLongitude
	}
	if !lastSeenAtEqual(previous.LastSeenAt, current.LastSeenAt) {
		changes["last_seen_at"] = current.LastSeenAt
		changes["compute_capacity_json"] = current.ComputeCapacityJSON
		changes["compute_capacity_at"] = current.ComputeCapacityAt
	}
	return changes
}

func coordinatesEqual(before *float64, after *float64) bool {
	if before == nil || after == nil {
		return before == after
	}
	return *before == *after
}

func lastSeenAtEqual(before *time.Time, after *time.Time) bool {
	if before == nil || after == nil {
		return before == after
	}
	return before.Equal(*after)
}
