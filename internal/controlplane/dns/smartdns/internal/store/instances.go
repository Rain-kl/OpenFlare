// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

// Instance stores a registered embedded or standalone SmartDNS authoritative server instance.
type Instance struct {
	ID                    uint       `json:"id" gorm:"primaryKey;autoIncrement"`
	InstanceID            string     `json:"instance_id" gorm:"column:instance_id;size:64;not null;uniqueIndex:uidx_of_dns_instances_instance_id"`
	Name                  string     `json:"name" gorm:"size:128;not null"`
	Mode                  string     `json:"mode" gorm:"size:16;not null;default:'standalone'"`
	PublicAddr            string     `json:"public_addr" gorm:"size:128;not null;default:''"`
	ListenAddr            string     `json:"listen_addr" gorm:"size:64;not null;default:':53'"`
	GeoName               string     `json:"geo_name" gorm:"size:128;not null;default:''"`
	GeoLatitude           *float64   `json:"geo_latitude"`
	GeoLongitude          *float64   `json:"geo_longitude"`
	AccessToken           string     `json:"-" gorm:"column:access_token;size:128;not null;default:'';index:idx_of_dns_instances_token"`
	Version               string     `json:"version" gorm:"column:version;size:64;not null;default:''"`
	Status                string     `json:"status" gorm:"column:status;size:16;not null;default:'pending'"`
	SnapshotVersion       uint64     `json:"snapshot_version" gorm:"column:snapshot_version;not null;default:0"`
	SnapshotETag          string     `json:"snapshot_etag" gorm:"column:snapshot_etag;size:64;not null;default:''"`
	QPS                   float64    `json:"qps" gorm:"column:qps;not null;default:0"`
	P50Ms                 float64    `json:"p50_ms" gorm:"column:p50_ms;not null;default:0"`
	P95Ms                 float64    `json:"p95_ms" gorm:"column:p95_ms;not null;default:0"`
	P99Ms                 float64    `json:"p99_ms" gorm:"column:p99_ms;not null;default:0"`
	SuccessTotal          uint64     `json:"success_total" gorm:"column:success_total;not null;default:0"`
	ErrorTotal            uint64     `json:"error_total" gorm:"column:error_total;not null;default:0"`
	CacheHitRatio         float64    `json:"cache_hit_ratio" gorm:"column:cache_hit_ratio;not null;default:0"`
	CPUUsagePercent       float64    `json:"cpu_usage_percent" gorm:"column:cpu_usage_percent;not null;default:0"`
	MemoryUsagePercent    float64    `json:"memory_usage_percent" gorm:"column:memory_usage_percent;not null;default:0"`
	RemoteUpdateSupported bool       `json:"remote_update_supported" gorm:"not null;default:false"`
	UpdateRequestID       string     `json:"-" gorm:"size:32;not null;default:''"`
	UpdateChannel         string     `json:"update_channel" gorm:"size:16;not null;default:''"`
	UpdateStatus          string     `json:"update_status" gorm:"size:16;not null;default:''"`
	UpdateRequestedAt     *time.Time `json:"update_requested_at"`
	LastSeenAt            *time.Time `json:"last_seen_at"`
	LastError             string     `json:"last_error" gorm:"type:text;not null;default:''"`
	QuarantinedAt         *time.Time `json:"quarantined_at"`
	QuarantineReason      string     `json:"quarantine_reason" gorm:"size:255;not null;default:''"`
	CreatedAt             time.Time  `json:"created_at" gorm:"autoCreateTime"`
	UpdatedAt             time.Time  `json:"updated_at" gorm:"autoUpdateTime"`
}

// TableName returns the GORM table name.
func (Instance) TableName() string {
	return "of_dns_instances"
}

// IsQuarantined reports whether the DNS instance has been quarantined.
func (d *Instance) IsQuarantined() bool {
	return d != nil && d.QuarantinedAt != nil && !d.QuarantinedAt.IsZero()
}

// EnsureEmbeddedDNSInstance upserts the controller-managed embedded SmartDNS instance record.
func EnsureEmbeddedDNSInstance(ctx context.Context, instance *Instance) (*Instance, error) {
	if instance == nil {
		return nil, gorm.ErrRecordNotFound
	}
	var out Instance
	err := db.DB(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Where("instance_id = ?", instance.InstanceID).First(&out).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			out = *instance
			return tx.Create(&out).Error
		}
		if err != nil {
			return err
		}
		updates := map[string]any{
			"name":          instance.Name,
			"mode":          instance.Mode,
			"listen_addr":   instance.ListenAddr,
			"public_addr":   instance.PublicAddr,
			"geo_name":      instance.GeoName,
			"geo_latitude":  instance.GeoLatitude,
			"geo_longitude": instance.GeoLongitude,
			"version":       instance.Version,
		}
		if strings.TrimSpace(out.AccessToken) == "" && strings.TrimSpace(instance.AccessToken) != "" {
			updates["access_token"] = instance.AccessToken
		}
		if err := tx.Model(&out).Updates(updates).Error; err != nil {
			return err
		}
		return tx.Where("instance_id = ?", instance.InstanceID).First(&out).Error
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ListDNSInstances returns all SmartDNS instances ordered with embedded instances first.
func ListDNSInstances(ctx context.Context) ([]Instance, error) {
	var items []Instance
	if err := db.DB(ctx).Order("mode ASC, id ASC").Find(&items).Error; err != nil {
		return nil, err
	}
	return items, nil
}

// GetDNSInstanceByID returns a SmartDNS instance by database ID.
func GetDNSInstanceByID(ctx context.Context, id uint) (*Instance, error) {
	var item Instance
	if err := db.DB(db.WithPrimaryReads(ctx)).First(&item, id).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

// GetDNSInstanceByInstanceID returns a SmartDNS instance by its logical instance_id.
func GetDNSInstanceByInstanceID(ctx context.Context, instanceID string) (*Instance, error) {
	var item Instance
	if err := db.DB(db.WithPrimaryReads(ctx)).Where("instance_id = ?", strings.TrimSpace(instanceID)).First(&item).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

// GetDNSInstanceByAccessToken looks up a SmartDNS instance by its bearer access token.
func GetDNSInstanceByAccessToken(ctx context.Context, token string) (*Instance, error) {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var item Instance
	if err := db.DB(db.WithPrimaryReads(ctx)).Where("access_token = ?", trimmed).First(&item).Error; err != nil {
		return nil, err
	}
	return &item, nil
}

// CreateDNSInstance persists a new SmartDNS instance record.
func CreateDNSInstance(ctx context.Context, item *Instance) error {
	return db.DB(ctx).Create(item).Error
}

// UpdateDNSInstanceFields updates explicit columns of a SmartDNS instance.
func UpdateDNSInstanceFields(ctx context.Context, item *Instance, fields ...string) error {
	return db.DB(ctx).Model(item).Select(fields).Updates(item).Error
}

// UpdateDNSInstanceRuntime updates runtime status/telemetry columns for a SmartDNS instance.
func UpdateDNSInstanceRuntime(ctx context.Context, instanceID string, updates map[string]any) error {
	if len(updates) == 0 {
		return nil
	}
	res := db.DB(ctx).Model(&Instance{}).
		Where("instance_id = ?", strings.TrimSpace(instanceID)).
		Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// DeleteDNSInstance deletes a SmartDNS instance by database ID.
func DeleteDNSInstance(ctx context.Context, id uint) error {
	res := db.DB(ctx).Where("id = ?", id).Delete(&Instance{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// ErrDNSUpdateUnavailable reports that at least one selected instance could not accept the request.
var ErrDNSUpdateUnavailable = errors.New("selected DNS instances cannot accept an update")

// QueueDNSInstanceUpdates atomically queues the channel on every selected eligible instance.
func QueueDNSInstanceUpdates(ctx context.Context, ids []uint, requestID, channel string, now, onlineSince, expiry time.Time) error {
	return db.DB(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&Instance{}).
			Where("id IN ? AND mode = ? AND quarantined_at IS NULL", ids, model.DNSInstanceModeStandalone).
			Where("remote_update_supported = ? AND last_seen_at >= ?", true, onlineSince).
			Where("(update_status NOT IN ? OR update_requested_at <= ?)", []string{model.DNSUpdateQueued, model.DNSUpdateRunning}, expiry).
			Updates(map[string]any{"update_request_id": requestID, "update_channel": channel, "update_status": model.DNSUpdateQueued, "update_requested_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != int64(len(ids)) {
			return ErrDNSUpdateUnavailable
		}
		return nil
	})
}

// AcknowledgeDNSInstanceUpdate applies a receipt only to the current, nonterminal request.
func AcknowledgeDNSInstanceUpdate(ctx context.Context, instanceID, requestID, status string) error {
	return db.DB(ctx).Model(&Instance{}).
		Where("instance_id = ? AND update_request_id = ? AND update_status IN ?", instanceID, requestID, []string{model.DNSUpdateQueued, model.DNSUpdateRunning}).
		Update("update_status", status).Error
}
