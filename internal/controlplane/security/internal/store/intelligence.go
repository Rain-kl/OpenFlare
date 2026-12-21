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
	Paused                 bool
	ID                     int
	Revision               int64
	Backend                string
	AfterID, ThroughID     uint64
	LastIP                 string
	StartedUs, RefreshedUs int64
	Processed, Total       int64
	ElapsedUs              int64
	LeaseToken             string
	LeaseUntilUs           int64
	LastError              string
}

// TableName identifies the singleton controller checkpoint.
func (IntelligenceProgress) TableName() string { return "of_intelligence_progress" }

// AssessmentRow stores a versioned IP threat posture snapshot without raw requests.
type AssessmentRow struct {
	RemoteAddr      string
	AssessedUs      int64
	Score           int
	Observed        int
	Eligible        int
	Episodes        int
	LastHitUs       int64
	WindowTruncated bool
	MixedTraffic    bool
	SignalsJSON     string
	ModelVersion    string
}

// TableName identifies the versioned results.
func (AssessmentRow) TableName() string { return "of_ip_assessments" }

// RequestReplay atomically reserves the next sweep when idle or paused without
// an active lease. Incrementing revision fences any stale in-flight page.
func RequestReplay(ctx context.Context, now int64) (bool, error) {
	result := db.DB(db.WithPrimaryReads(ctx)).Exec(`UPDATE of_intelligence_progress SET
    revision=revision+1, replay_us=?, replaying=true, paused=false, after_id=0, through_id=0,
    last_ip='', started_us=0, refreshed_us=0, processed=0, total=0,
    elapsed_us=0, lease_token='', lease_until_us=0, last_error=''
    WHERE id=1 AND ((through_id=0 AND replaying=false) OR paused=true)
    AND (lease_token='' OR lease_until_us<=?)
    AND EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value='true')
    AND NOT EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value='migrating')`,
		now, now, model.ConfigKeyIntelligenceEngineEnabled, model.ConfigKeyLogDBMigration)
	return result.RowsAffected == 1, result.Error
}

// AcquireAnalysisLease claims single-active batch execution rights when unpaused
// and no valid lease is held.
func AcquireAnalysisLease(ctx context.Context, token string, nowUs, leaseUntilUs int64) (bool, error) {
	result := db.DB(db.WithPrimaryReads(ctx)).Exec(`UPDATE of_intelligence_progress SET
    lease_token=?, lease_until_us=?
    WHERE id=1 AND paused=false AND (lease_token='' OR lease_until_us<=?)
    AND EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value='true')
    AND NOT EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value='migrating')`,
		token, leaseUntilUs, nowUs, model.ConfigKeyIntelligenceEngineEnabled, model.ConfigKeyLogDBMigration)
	return result.RowsAffected == 1, result.Error
}

// RenewAnalysisLease extends the active lease while it matches token and remains unpaused.
func RenewAnalysisLease(ctx context.Context, token string, leaseUntilUs int64) (bool, error) {
	result := db.DB(db.WithPrimaryReads(ctx)).Exec(`UPDATE of_intelligence_progress SET
    lease_until_us=?
    WHERE id=1 AND lease_token=? AND paused=false
    AND EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value='true')
    AND NOT EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value='migrating')`,
		leaseUntilUs, token, model.ConfigKeyIntelligenceEngineEnabled, model.ConfigKeyLogDBMigration)
	return result.RowsAffected == 1, result.Error
}

// ReleaseAnalysisLease clears the lease held by token and optionally updates last_error.
func ReleaseAnalysisLease(ctx context.Context, token string, lastErr *string) error {
	conn := db.DB(db.WithPrimaryReads(ctx))
	if lastErr != nil {
		return conn.Exec(`UPDATE of_intelligence_progress SET lease_token='', lease_until_us=0, last_error=? WHERE id=1 AND lease_token=?`, *lastErr, token).Error
	}
	return conn.Exec(`UPDATE of_intelligence_progress SET lease_token='', lease_until_us=0 WHERE id=1 AND lease_token=?`, token).Error
}

// PauseAnalysis freezes batch progress while keeping breakpoints intact and
// bumping revision to fence any in-flight page commit.
func PauseAnalysis(ctx context.Context) (bool, error) {
	result := db.DB(db.WithPrimaryReads(ctx)).Exec(`UPDATE of_intelligence_progress SET
    paused=true, revision=revision+1, lease_token='', lease_until_us=0
    WHERE id=1 AND EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value='true')`,
		model.ConfigKeyIntelligenceEngineEnabled)
	return result.RowsAffected == 1, result.Error
}

// ResumeAnalysis clears the paused flag and last error while preserving checkpoints.
func ResumeAnalysis(ctx context.Context) (bool, error) {
	result := db.DB(db.WithPrimaryReads(ctx)).Exec(`UPDATE of_intelligence_progress SET
    paused=false, last_error=''
    WHERE id=1
    AND EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value='true')
    AND NOT EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value='migrating')`,
		model.ConfigKeyIntelligenceEngineEnabled, model.ConfigKeyLogDBMigration)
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
 WHERE a.score > 0 AND a.last_hit_us >= ? AND NOT EXISTS
 (SELECT 1 FROM of_ip_assessments b WHERE b.remote_addr=a.remote_addr AND b.assessed_us>a.assessed_us)
 ORDER BY a.last_hit_us DESC, a.remote_addr LIMIT 10`, since).Scan(&rows).Error
	return rows, err
}

// LatestAssessmentsAbove returns the newest retained assessment per address
// whose score exceeds threshold within [since, until].
func LatestAssessmentsAbove(ctx context.Context, threshold int, since, until int64) ([]AssessmentRow, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []AssessmentRow
	err := conn.Raw(`SELECT a.* FROM of_ip_assessments a
 WHERE a.score > ?
   AND a.eligible > 0
   AND a.observed > 0
   AND a.assessed_us >= ? AND a.assessed_us <= ?
   AND NOT EXISTS (
     SELECT 1 FROM of_ip_assessments b
     WHERE b.remote_addr = a.remote_addr
       AND b.assessed_us > a.assessed_us
       AND b.assessed_us <= ?
   )
 ORDER BY a.remote_addr`, threshold, since, until, until).Scan(&rows).Error
	return rows, err
}

// PublishAssessments commits only if the expected revision is still current.
// A disabled engine, paused state, lease loss, or migration invalidates in-flight work.
func PublishAssessments(ctx context.Context, p IntelligenceProgress, rows []AssessmentRow, pruneBefore int64, leaseToken string) (bool, error) {
	var committed bool
	err := db.WithinTx(ctx, func(ctx context.Context) error {
		tx := db.DB(ctx)
		prev := p.Revision
		p.Revision++
		p.LastError = ""
		query := tx.Model(&p).Where("revision = ?", prev).
			Where("paused = false").
			Where("EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value='true')", model.ConfigKeyIntelligenceEngineEnabled).
			Where("EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value=?)", model.ConfigKeyLogDatabase, p.Backend).
			Where("NOT EXISTS (SELECT 1 FROM w_system_configs WHERE key=? AND value='migrating')", model.ConfigKeyLogDBMigration)
		if leaseToken != "" {
			query = query.Where("lease_token = ?", leaseToken)
		}
		result := query.Select("*").Updates(&p)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		if result.RowsAffected != 1 {
			return errors.New("invalid intelligence checkpoint")
		}
		committed = true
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
	return committed, err
}

// AssessmentBucket counts distinct canonical addresses with a committed review in one time bucket.
type AssessmentBucket struct {
	Slot int
	IPs  int64
}

// AssessmentBuckets counts distinct canonical addresses per step-sized bucket in [from, until).
func AssessmentBuckets(ctx context.Context, from, until, step int64) ([]AssessmentBucket, error) {
	var buckets []AssessmentBucket
	err := db.DB(ctx).Raw(`SELECT (assessed_us - CAST(? AS BIGINT)) / CAST(? AS BIGINT) AS slot,
        COUNT(DISTINCT remote_addr) AS ips FROM of_ip_assessments
        WHERE assessed_us >= ? AND assessed_us < ? GROUP BY 1 ORDER BY 1`, from, step, from, until).Scan(&buckets).Error
	return buckets, err
}
