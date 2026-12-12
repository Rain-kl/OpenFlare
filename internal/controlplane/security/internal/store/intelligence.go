// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// IntelligenceProgress tracks a fixed high-water mark per sweep. A new arrival cannot keep the
// current page moving forever or change its denominator.
type IntelligenceProgress struct {
	ID                     int
	Revision               int64
	Backend                string
	AfterID, ThroughID     uint64
	LastIP                 string
	StartedUs, RefreshedUs int64
	Processed, Total       int64
}

// TableName identifies the singleton controller checkpoint.
func (IntelligenceProgress) TableName() string { return "of_intelligence_progress" }

// AssessmentRow stores a review version without raw requests.
type AssessmentRow struct {
	RemoteAddr                   string
	AssessedUs                   int64
	Observed, Eligible, Episodes int
	LastHitUs                    int64
	ModelVersion                 string
}

// TableName identifies the versioned results.
func (AssessmentRow) TableName() string { return "of_ip_assessments" }

// LoadProgress uses primary reads to resume after a restart.
func LoadProgress(ctx context.Context) (IntelligenceProgress, error) {
	var p IntelligenceProgress
	err := db.DB(db.WithPrimaryReads(ctx)).First(&p, 1).Error
	return p, err
}

// Assessments selects the latest version at or before the page cutoff.
func Assessments(ctx context.Context, ips []string, until int64) ([]AssessmentRow, error) {
	var rows []AssessmentRow
	err := db.DB(ctx).Raw(`SELECT a.* FROM of_ip_assessments a JOIN
 (SELECT remote_addr, MAX(assessed_us) AS at_us FROM of_ip_assessments
 WHERE remote_addr IN ? AND assessed_us <= ? GROUP BY remote_addr) v
 ON a.remote_addr=v.remote_addr AND a.assessed_us=v.at_us`, ips, until).Scan(&rows).Error
	return rows, err
}

// LatestFindings excludes superseded results even when the new score is zero.
func LatestFindings(ctx context.Context, since int64) ([]AssessmentRow, error) {
	var rows []AssessmentRow
	err := db.DB(ctx).Raw(`SELECT a.* FROM of_ip_assessments a
 WHERE a.episodes > 0 AND a.last_hit_us >= ? AND NOT EXISTS
 (SELECT 1 FROM of_ip_assessments b WHERE b.remote_addr=a.remote_addr AND b.assessed_us>a.assessed_us)
 ORDER BY a.last_hit_us DESC, a.remote_addr LIMIT 10`, since).Scan(&rows).Error
	return rows, err
}

// PublishAssessments commits only if the expected revision is still current.
// A disabled engine or a migration invalidates the in-flight work.
func PublishAssessments(ctx context.Context, p IntelligenceProgress, rows []AssessmentRow, pruneBefore int64) error {
	return db.WithinTx(ctx, func(ctx context.Context) error {
		tx := db.DB(ctx)
		prev := p.Revision
		p.Revision++
		result := tx.Model(&p).Where("revision = ?", prev).
			Where("EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value='true')", model.ConfigKeyIntelligenceEngineEnabled).
			Where("EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value=?)", model.ConfigKeyLogDatabase, p.Backend).
			Where("NOT EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value='migrating')", model.ConfigKeyLogDBMigration).
			Select("*").Updates(&p)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		if result.RowsAffected != 1 {
			return errors.New("invalid intelligence checkpoint")
		}
		if pruneBefore > 0 {
			if err := tx.Where("assessed_us < ?", pruneBefore).Delete(&AssessmentRow{}).Error; err != nil {
				return err
			}
		}
		if len(rows) == 0 {
			return nil
		}
		return tx.Create(&rows).Error
	})
}
