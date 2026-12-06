// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import "time"

const (
	// CFConnectionSourceDNSAccount imports credentials from an existing DNS account.
	CFConnectionSourceDNSAccount = "dns_account"
	// CFConnectionSourceStandalone stores an independent API token.
	CFConnectionSourceStandalone = "standalone"

	// CFConnectionStatusReady indicates the credential passed verification.
	CFConnectionStatusReady = "ready"
	// CFConnectionStatusError indicates the latest verification failed.
	CFConnectionStatusError = "error"

	// CFMemberSyncPending indicates synchronization is queued or required.
	CFMemberSyncPending = "pending"
	// CFMemberSyncing indicates a worker is reconciling the record.
	CFMemberSyncing = "syncing"
	// CFMemberSyncOK indicates the remote record matches the desired state.
	CFMemberSyncOK = "ok"
	// CFMemberSyncError indicates the latest reconciliation failed.
	CFMemberSyncError = "error"

	// CFPointingTargetModeNode binds group members to a managed edge node.
	CFPointingTargetModeNode = "node"
	// CFPointingTargetModeCustom binds group members to a custom DNS target.
	CFPointingTargetModeCustom = "custom"
	// CFPointingTargetModeSmartDNS delegates group domains via CNAME to OpenFlare SmartDNS.
	CFPointingTargetModeSmartDNS = "smartdns"

	tableOfCFConnections    = "of_cf_connections"
	tableOfCFPointingGroups = "of_cf_pointing_groups"
	tableOfCFPointingMember = "of_cf_pointing_members"
)

// CFConnection stores the single Cloudflare API credential source.
type CFConnection struct {
	ID            uint       `json:"id"`
	Source        string     `json:"source"`
	DNSAccountID  *uint      `json:"dns_account_id"`
	Authorization string     `json:"-"`
	Status        string     `json:"status"`
	VerifiedAt    *time.Time `json:"verified_at"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

type cfConnectionRow struct {
	ID            uint   `gorm:"primaryKey;autoIncrement"`
	Source        string `gorm:"size:32;not null;default:''"`
	DNSAccountID  *uint  `gorm:"index:idx_of_cf_connections_dns_account_id"`
	Authorization string `gorm:"type:text;not null;default:''"`
	Status        string `gorm:"size:16;not null;default:''"`
	VerifiedAt    *time.Time
	CreatedAt     time.Time `gorm:"autoCreateTime"`
	UpdatedAt     time.Time `gorm:"autoUpdateTime"`
}

// TableName returns the Cloudflare connection table name.
func (cfConnectionRow) TableName() string { return tableOfCFConnections }

// CFPointingGroup stores a reusable node target for DNS records.
type CFPointingGroup struct {
	ID                 uint      `json:"id"`
	Name               string    `json:"name"`
	TargetMode         string    `json:"target_mode"`
	RecordType         string    `json:"record_type"`
	RecordContent      string    `json:"record_content"`
	SmartDNSPolicyID   *uint     `json:"smartdns_policy_id"`
	SmartDNSTargetHost string    `json:"smartdns_target_host"`
	PrimaryNodeID      uint      `json:"primary_node_id"`
	BackupNodeID       *uint     `json:"backup_node_id"`
	ActiveNodeID       uint      `json:"active_node_id"`
	DefaultProxied     bool      `json:"default_proxied"`
	Enabled            bool      `json:"enabled"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
	// TTL 为 1 时表示自动；零值兼容旧分组的 300 秒 TTL。
	TTL int `json:"ttl"`
}

type cfPointingGroupRow struct {
	ID                 uint      `gorm:"primaryKey;autoIncrement"`
	Name               string    `gorm:"size:128;not null"`
	TargetMode         string    `gorm:"size:16;not null;default:'node'"`
	RecordType         string    `gorm:"size:8;not null;default:'A'"`
	RecordContent      string    `gorm:"size:255;not null;default:''"`
	SmartDNSPolicyID   *uint     `gorm:"column:smartdns_policy_id;index:idx_of_cf_pointing_groups_smartdns_policy"`
	SmartDNSTargetHost string    `gorm:"column:smartdns_target_host;size:255;not null;default:''"`
	PrimaryNodeID      uint      `gorm:"not null;index:idx_of_cf_pointing_groups_primary_node_id"`
	BackupNodeID       *uint     `gorm:"index:idx_of_cf_pointing_groups_backup_node_id"`
	ActiveNodeID       uint      `gorm:"not null;index:idx_of_cf_pointing_groups_active_node_id"`
	DefaultProxied     bool      `gorm:"not null;default:false"`
	Enabled            bool      `gorm:"not null;default:false"`
	CreatedAt          time.Time `gorm:"autoCreateTime"`
	UpdatedAt          time.Time `gorm:"autoUpdateTime"`
	TTL                int       `gorm:"not null;default:0"`
}

// TableName returns the Cloudflare pointing group table name.
func (cfPointingGroupRow) TableName() string { return tableOfCFPointingGroups }

// CFPointingMember stores one managed ZoneDomain A record.
type CFPointingMember struct {
	ID           uint       `json:"id"`
	GroupID      uint       `json:"group_id"`
	ZoneDomainID uint       `json:"zone_domain_id"`
	Proxied      bool       `json:"proxied"`
	DNSAccountID *uint      `json:"dns_account_id"`
	CFZoneID     string     `json:"cf_zone_id"`
	CFRecordID   string     `json:"cf_record_id"`
	DesiredIP    string     `json:"desired_ip"`
	SyncStatus   string     `json:"sync_status"`
	LastError    string     `json:"last_error"`
	SyncedAt     *time.Time `json:"synced_at"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type cfPointingMemberRow struct {
	ID           uint   `gorm:"primaryKey;autoIncrement"`
	GroupID      uint   `gorm:"not null;index:idx_of_cf_pointing_members_group_id"`
	ZoneDomainID uint   `gorm:"not null;uniqueIndex:idx_of_cf_pointing_members_zone_domain_id"`
	Proxied      bool   `gorm:"not null;default:false"`
	DNSAccountID *uint  `gorm:"index:idx_of_cf_pointing_members_dns_account"`
	CFZoneID     string `gorm:"type:text;not null;default:''"`
	CFRecordID   string `gorm:"size:64;not null;default:''"`
	DesiredIP    string `gorm:"size:64;not null;default:''"`
	SyncStatus   string `gorm:"size:16;not null;default:'pending'"`
	LastError    string `gorm:"type:text;not null;default:''"`
	SyncedAt     *time.Time
	CreatedAt    time.Time `gorm:"autoCreateTime"`
	UpdatedAt    time.Time `gorm:"autoUpdateTime"`
}

// TableName returns the Cloudflare pointing member table name.
func (cfPointingMemberRow) TableName() string { return tableOfCFPointingMember }
