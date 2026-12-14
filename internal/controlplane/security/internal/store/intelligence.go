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
	ReplayUs               int64
	Replaying              bool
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
	ScanHits, LegacyHits, SeriesHits int
	HTTPChecked                      *int // nil on snapshots predating the Hub detector
	HTTPUnknown, HTTPHits            int
	UnattributedHits                 *int
	WindowTruncated                  bool
	ScanScore                        int
	RemoteAddr                       string
	AssessedUs                       int64
	Observed, Eligible, Episodes     int
	LastHitUs                        int64
	ModelVersion                     string
}

// TableName identifies the versioned results.
func (AssessmentRow) TableName() string { return "of_ip_assessments" }

// RequestReplay atomically reserves the next sweep. Incrementing revision
// fences an idle worker that has already read the previous checkpoint.
func RequestReplay(ctx context.Context, now int64) (bool, error) {
	result := db.DB(db.WithPrimaryReads(ctx)).Exec(`UPDATE of_intelligence_progress SET
    revision=revision+1, replay_us=?, replaying=true, after_id=0, refreshed_us=0,
    last_ip='', started_us=0, processed=0, total=0
    WHERE id=1 AND through_id=0 AND replaying=false
    AND EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value='true')
    AND NOT EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value='migrating')`,
		now, model.ConfigKeyIntelligenceEngineEnabled, model.ConfigKeyLogDBMigration)
	return result.RowsAffected == 1, result.Error
}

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
 WHERE (a.episodes > 0 OR a.http_hits > 0) AND a.last_hit_us >= ? AND NOT EXISTS
 (SELECT 1 FROM of_ip_assessments b WHERE b.remote_addr=a.remote_addr AND b.assessed_us>a.assessed_us)
 ORDER BY a.last_hit_us DESC, a.remote_addr LIMIT 10`, since).Scan(&rows).Error
	return rows, err
}

// LatestAssessmentsAbove returns the newest retained assessment per address
// whose score components exceed threshold within [since, until].
func LatestAssessmentsAbove(ctx context.Context, threshold int, since, until int64) ([]AssessmentRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []AssessmentRow
	err := conn.Raw(`SELECT a.* FROM of_ip_assessments a
 WHERE (a.episodes > ? OR a.scan_score > ?)
   AND (a.eligible > 0 OR a.legacy_hits > 0)
   AND a.observed > 0
   AND a.assessed_us >= ? AND a.assessed_us <= ?
   AND NOT EXISTS (
     SELECT 1 FROM of_ip_assessments b
     WHERE b.remote_addr = a.remote_addr
       AND b.assessed_us > a.assessed_us
       AND b.assessed_us <= ?
   )
 ORDER BY a.remote_addr`, threshold, threshold, since, until, until).Scan(&rows).Error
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

// AssessmentBucket counts distinct canonical addresses with a committed review in one time bucket.
type AssessmentBucket struct {
	Slot int
	IPs  int64
}

func AssessmentBuckets(ctx context.Context, from, until, step int64) ([]AssessmentBucket, error) {
	var buckets []AssessmentBucket
	err := db.DB(ctx).Raw(`SELECT (assessed_us - CAST(? AS BIGINT)) / CAST(? AS BIGINT) AS slot,
        COUNT(DISTINCT remote_addr) AS ips FROM of_ip_assessments
        WHERE assessed_us >= ? AND assessed_us < ? GROUP BY 1 ORDER BY 1`, from, step, from, until).Scan(&buckets).Error
	return buckets, err
}
