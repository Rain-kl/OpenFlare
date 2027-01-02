// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SystemProfile stores the latest Komari-aligned node system profile.
type SystemProfile struct {
	ID               uint      `json:"id" gorm:"primaryKey;autoIncrement"`
	NodeID           string    `json:"node_id" gorm:"uniqueIndex;size:64;not null"`
	Hostname         string    `json:"hostname" gorm:"size:255"`
	OSName           string    `json:"os_name" gorm:"size:128"`
	OSVersion        string    `json:"os_version" gorm:"size:128"`
	KernelVersion    string    `json:"kernel_version" gorm:"size:128"`
	Architecture     string    `json:"architecture" gorm:"size:64"`
	CPUModel         string    `json:"cpu_model" gorm:"size:255"`
	CPUCores         int       `json:"cpu_cores"`
	CPUPhysicalCores int       `json:"cpu_physical_cores" gorm:"column:cpu_physical_cores;not null;default:0"`
	Virtualization   string    `json:"virtualization" gorm:"column:virtualization;size:64;not null;default:''"`
	GPUName          string    `json:"gpu_name" gorm:"column:gpu_name;size:255;not null;default:''"`
	TotalMemoryBytes int64     `json:"total_memory_bytes"`
	SwapTotalBytes   int64     `json:"swap_total_bytes" gorm:"column:swap_total_bytes;not null;default:0"`
	TotalDiskBytes   int64     `json:"total_disk_bytes"`
	IPv4             string    `json:"ipv4" gorm:"column:ipv4;size:64;not null;default:''"`
	IPv6             string    `json:"ipv6" gorm:"column:ipv6;size:128;not null;default:''"`
	ProbeVersion     string    `json:"probe_version" gorm:"column:probe_version;size:64;not null;default:''"`
	UptimeSeconds    int64     `json:"uptime_seconds"`
	ReportedAt       time.Time `json:"reported_at" gorm:"index"`
	CreatedAt        time.Time `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt        time.Time `json:"updated_at" gorm:"autoUpdateTime"`
}

// TableName returns the GORM table name.
func (SystemProfile) TableName() string {
	return "of_node_system_profiles"
}

// ListAddresses loads both families in one query for node lists and DNS publication.
func ListAddresses(ctx context.Context, ids []string) (map[string]SystemProfile, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []SystemProfile
	if err := conn.Select(columnNodeID, "ipv4", "ipv6").Where("node_id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	result := make(map[string]SystemProfile, len(rows))
	for _, p := range rows {
		result[p.NodeID] = p
	}
	return result, nil
}

// ListOperatingSystems returns OS names for the requested nodes.
func ListOperatingSystems(ctx context.Context, nodeIDs []string) (map[string]string, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var profiles []SystemProfile
	if err := conn.Select(columnNodeID, "os_name").Where("node_id IN ?", nodeIDs).Find(&profiles).Error; err != nil {
		return nil, err
	}
	names := make(map[string]string, len(profiles))
	for _, profile := range profiles {
		names[profile.NodeID] = profile.OSName
	}
	return names, nil
}

// ListCPUCores returns the reported logical CPU core count for each requested node.
func ListCPUCores(ctx context.Context, nodeIDs []string) (map[string]int, error) {
	if len(nodeIDs) == 0 {
		return map[string]int{}, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var profiles []SystemProfile
	if err := conn.Select(columnNodeID, "cpu_cores").Where("node_id IN ?", nodeIDs).Find(&profiles).Error; err != nil {
		return nil, err
	}
	cores := make(map[string]int, len(profiles))
	for _, profile := range profiles {
		cores[profile.NodeID] = profile.CPUCores
	}
	return cores, nil
}

// GetSystemProfile returns the system profile for a node.
func GetSystemProfile(ctx context.Context, nodeID string) (*SystemProfile, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var profile SystemProfile
	if err := conn.Where("node_id = ?", nodeID).First(&profile).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) || db.IsMissingTableError(err) {
			return nil, gorm.ErrRecordNotFound
		}
		return nil, err
	}
	return &profile, nil
}

// SaveSystemProfile inserts or updates the latest system profile for a node.
func SaveSystemProfile(ctx context.Context, record *SystemProfile) error {
	if record == nil {
		return nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return db.ErrDatabaseNotInitialized
	}

	return conn.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: columnNodeID}},
		DoUpdates: clause.AssignmentColumns([]string{
			"hostname",
			"os_name",
			"os_version",
			"kernel_version",
			"architecture",
			"cpu_model",
			"cpu_cores",
			"cpu_physical_cores",
			"virtualization",
			"gpu_name",
			"total_memory_bytes",
			"swap_total_bytes",
			"total_disk_bytes",
			"ipv4",
			"ipv6",
			"probe_version",
			"uptime_seconds",
			"reported_at",
			"updated_at",
		}),
	}).Create(record).Error
}
