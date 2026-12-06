// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package fixtures

import "time"

// SystemProfile stores the latest Komari-aligned node system profile.
type SystemProfile struct {
	ID               uint   `gorm:"primaryKey;autoIncrement"`
	NodeID           string `gorm:"uniqueIndex;size:64;not null"`
	Hostname         string `gorm:"size:255"`
	OSName           string `gorm:"size:128"`
	OSVersion        string `gorm:"size:128"`
	KernelVersion    string `gorm:"size:128"`
	Architecture     string `gorm:"size:64"`
	CPUModel         string `gorm:"size:255"`
	CPUCores         int
	CPUPhysicalCores int    `gorm:"column:cpu_physical_cores;not null;default:0"`
	Virtualization   string `gorm:"column:virtualization;size:64;not null;default:''"`
	GPUName          string `gorm:"column:gpu_name;size:255;not null;default:''"`
	TotalMemoryBytes int64
	SwapTotalBytes   int64 `gorm:"column:swap_total_bytes;not null;default:0"`
	TotalDiskBytes   int64
	IPv4             string `gorm:"column:ipv4;size:64;not null;default:''"`
	IPv6             string `gorm:"column:ipv6;size:128;not null;default:''"`
	ProbeVersion     string `gorm:"column:probe_version;size:64;not null;default:''"`
	UptimeSeconds    int64
	ReportedAt       time.Time `gorm:"index"`
	CreatedAt        time.Time `gorm:"autoCreateTime"`
	UpdatedAt        time.Time `gorm:"autoUpdateTime"`
}

// TableName returns the GORM table name.
func (SystemProfile) TableName() string {
	return "of_node_system_profiles"
}
