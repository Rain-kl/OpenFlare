// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package fixtures

import (
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/nodeops"
)

// OpenFlarePingTask is a GORM schema fixture for tests.
type OpenFlarePingTask struct {
	ID        uint                    `json:"id" gorm:"primaryKey;autoIncrement"`
	Weight    int                     `json:"weight" gorm:"column:weight;not null;default:0;index"`
	Name      string                  `json:"name" gorm:"column:name;size:255;not null;index"`
	Clients   nodeops.StringSliceJSON `json:"clients" gorm:"column:clients;type:text;not null;default:'[]'"`
	DefaultOn bool                    `json:"default_on" gorm:"column:all_clients;not null;default:false"`
	Type      string                  `json:"type" gorm:"column:type;size:16;not null;default:'icmp'"`
	Target    string                  `json:"target" gorm:"column:target;size:255;not null"`
	Interval  int                     `json:"interval" gorm:"column:interval;not null;default:60"`
	CreatedAt time.Time               `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt time.Time               `json:"updated_at" gorm:"autoUpdateTime"`
}

// TableName returns the GORM table name.
func (OpenFlarePingTask) TableName() string {
	return "of_ping_tasks"
}
