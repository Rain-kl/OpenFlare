// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// SystemProfile presents the latest Komari-aligned node system profile.
type SystemProfile struct {
	ID               uint      `json:"id"`
	NodeID           string    `json:"node_id"`
	Hostname         string    `json:"hostname"`
	OSName           string    `json:"os_name"`
	OSVersion        string    `json:"os_version"`
	KernelVersion    string    `json:"kernel_version"`
	Architecture     string    `json:"architecture"`
	CPUModel         string    `json:"cpu_model"`
	CPUCores         int       `json:"cpu_cores"`
	CPUPhysicalCores int       `json:"cpu_physical_cores"`
	Virtualization   string    `json:"virtualization"`
	GPUName          string    `json:"gpu_name"`
	TotalMemoryBytes int64     `json:"total_memory_bytes"`
	SwapTotalBytes   int64     `json:"swap_total_bytes"`
	TotalDiskBytes   int64     `json:"total_disk_bytes"`
	IPv4             string    `json:"ipv4"`
	IPv6             string    `json:"ipv6"`
	ProbeVersion     string    `json:"probe_version"`
	UptimeSeconds    int64     `json:"uptime_seconds"`
	ReportedAt       time.Time `json:"reported_at"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
} // @name model.OpenFlareNodeSystemProfile

// SaveSystemProfile records the latest profile from an authenticated node.
func SaveSystemProfile(ctx context.Context, nodeID string, profile *protocol.NodeSystemProfile, reportedAt time.Time) error {
	return store.SaveSystemProfile(ctx, buildSystemProfile(nodeID, profile, reportedAt))
}

// GetSystemProfile returns the node's last reported system profile.
func GetSystemProfile(ctx context.Context, nodeID string) (*SystemProfile, error) {
	row, err := store.GetSystemProfile(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	view := SystemProfile(*row)
	return &view, nil
}

// ListOperatingSystems returns the reported OS name for each requested node.
func ListOperatingSystems(ctx context.Context, nodeIDs []string) (map[string]string, error) {
	return store.ListOperatingSystems(ctx, nodeIDs)
}

// ListCPUCores returns the reported logical CPU core count for each requested node.
func ListCPUCores(ctx context.Context, nodeIDs []string) (map[string]int, error) {
	return store.ListCPUCores(ctx, nodeIDs)
}

func buildSystemProfile(nodeID string, profile *protocol.NodeSystemProfile, reportedAt time.Time) *store.SystemProfile {
	if profile == nil {
		return nil
	}
	if profile.ReportedAtUnix > 0 {
		reportedAt = time.Unix(profile.ReportedAtUnix, 0).UTC()
	}
	return &store.SystemProfile{
		NodeID:           nodeID,
		Hostname:         strings.TrimSpace(profile.Hostname),
		OSName:           strings.TrimSpace(profile.OSName),
		OSVersion:        strings.TrimSpace(profile.OSVersion),
		KernelVersion:    strings.TrimSpace(profile.KernelVersion),
		Architecture:     strings.TrimSpace(profile.Architecture),
		CPUModel:         strings.TrimSpace(profile.CPUModel),
		CPUCores:         profile.CPUCores,
		CPUPhysicalCores: profile.CPUPhysicalCores,
		Virtualization:   strings.TrimSpace(profile.Virtualization),
		GPUName:          strings.TrimSpace(profile.GPUName),
		TotalMemoryBytes: profile.TotalMemoryBytes,
		SwapTotalBytes:   profile.SwapTotalBytes,
		TotalDiskBytes:   profile.TotalDiskBytes,
		IPv4:             strings.TrimSpace(profile.IPv4),
		IPv6:             strings.TrimSpace(profile.IPv6),
		ProbeVersion:     strings.TrimSpace(profile.ProbeVersion),
		UptimeSeconds:    profile.UptimeSeconds,
		ReportedAt:       reportedAt,
	}
}
