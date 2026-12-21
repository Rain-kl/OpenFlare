// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

var (
	// ErrRequestDetailsPending prevents a cutover from discarding an
	// attachment or leaving a second copy outside active retention.
	ErrRequestDetailsPending = errors.New("request details remain")
	// ErrRequestDetailUnavailable covers missing or ambiguous attachments.
	ErrRequestDetailUnavailable = errors.New("request detail unavailable")
	// ErrRequestDetailExpired is distinct while the row awaits cleanup.
	ErrRequestDetailExpired = errors.New("request detail expired")
)

const (
	// Two existence checks return one row without counting all attachments.
	checkDetailsSQL = `SELECT
        (SELECT count(*) FROM (SELECT 1 FROM of_request_details WHERE expires_at_unix_us > ? LIMIT 1) AS live_rows),
        (SELECT count(*) FROM (SELECT 1 FROM of_request_details WHERE expires_at_unix_us <= ? LIMIT 1) AS expired_rows)`
	maxDetailRows         = 32
	detailUniquenessLimit = 2
	// Do not even transfer the projection out of the DB after absolute expiry.
	detailColumns = "access_log_id, logged_at, request_id, node_id, site_route_id, site_release_sequence, site_payload_checksum, expires_at_unix_us, CASE WHEN expires_at_unix_us > ? THEN detail_json ELSE '' END AS detail_json"

	detailCipherPrefix = "enc:v1:"
	detailKeyContext   = "openflare:request_detail:v1:"
)

// Never log backend errors which may contain request data.
func validProjection(content string) (*m.RequestProjection, bool) {
	var p m.RequestProjection
	if content == "" || len(content) > m.MaxRequestProjectionBytes || json.Unmarshal([]byte(content), &p) != nil || p.Canonical() != content {
		return nil, false
	}
	return &p, true
}

func detailEncryptionKey() ([]byte, bool) {
	if config.Config == nil {
		return nil, false
	}
	secret := config.Config.App.SessionSecret
	if strings.TrimSpace(secret) == "" {
		return nil, false
	}
	sum := sha256.Sum256([]byte(detailKeyContext + secret))
	return sum[:], true
}

func detailAAD(r *m.RequestDetail) []byte {
	return []byte(fmt.Sprintf("%d|%d|%s|%s|%d|%d|%s",
		r.AccessLogID,
		logTimestamp(r.LoggedAt).UnixMicro(),
		r.RequestID,
		r.NodeID,
		r.SiteRouteID,
		r.SiteReleaseSequence,
		r.SitePayloadChecksum,
	))
}

func sealDetailProjection(key []byte, row *m.RequestDetail) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", ErrRequestDetailUnavailable
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", ErrRequestDetailUnavailable
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", ErrRequestDetailUnavailable
	}
	sealed := gcm.Seal(nonce, nonce, []byte(row.Projection), detailAAD(row))
	encoded := detailCipherPrefix + base64.StdEncoding.EncodeToString(sealed)
	if len(encoded) > m.MaxStoredRequestDetailBytes {
		return "", ErrRequestDetailUnavailable
	}
	return encoded, nil
}

func openDetailProjection(row *m.RequestDetail) (string, error) {
	if !strings.HasPrefix(row.Projection, detailCipherPrefix) {
		return row.Projection, nil
	}
	key, ok := detailEncryptionKey()
	if !ok {
		return "", ErrRequestDetailUnavailable
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(row.Projection, detailCipherPrefix))
	if err != nil {
		return "", ErrRequestDetailUnavailable
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", ErrRequestDetailUnavailable
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", ErrRequestDetailUnavailable
	}
	nonceSize := gcm.NonceSize()
	if len(raw) < nonceSize {
		return "", ErrRequestDetailUnavailable
	}
	plaintext, err := gcm.Open(nil, raw[:nonceSize], raw[nonceSize:], detailAAD(row))
	if err != nil {
		return "", ErrRequestDetailUnavailable
	}
	return string(plaintext), nil
}

func prepareDetailsForStorage(rows []m.RequestDetail) ([]m.RequestDetail, error) {
	if len(rows) > maxDetailRows {
		return nil, ErrRequestDetailUnavailable
	}
	key, ok := detailEncryptionKey()
	if !ok {
		return nil, ErrRequestDetailUnavailable
	}
	now := time.Now().UnixMicro()
	seen := make(map[uint64]bool, len(rows))
	sealed := make([]m.RequestDetail, len(rows))
	for i := range rows {
		row := rows[i]
		row.LoggedAt = logTimestamp(row.LoggedAt)
		if seen[row.AccessLogID] || row.AccessLogID == 0 || row.RequestID == "" || row.NodeID == "" ||
			row.SiteRouteID == 0 || row.SiteReleaseSequence <= 0 || row.SitePayloadChecksum == "" ||
			row.ExpiresAtUnixUs <= row.LoggedAt.UnixMicro() || row.ExpiresAtUnixUs <= now {
			return nil, ErrRequestDetailUnavailable
		}
		if _, ok := validProjection(row.Projection); !ok {
			return nil, ErrRequestDetailUnavailable
		}
		ciphertext, err := sealDetailProjection(key, &row)
		if err != nil {
			return nil, err
		}
		row.Projection = ciphertext
		sealed[i] = row
		seen[row.AccessLogID] = true
	}
	return sealed, nil
}

func detailEligible(parent *model.OpenFlareAccessLog) bool {
	return parent != nil && parent.ID != 0 && parent.DetailState == "collected" && (parent.WAFAction == "observed" || parent.WAFAction == wafActionBlocked) &&
		parent.RequestID != "" && parent.NodeID != "" && parent.SiteRouteID != 0 && parent.SiteReleaseSequence > 0 && parent.SitePayloadChecksum != ""
}

// Callers must authorize the parent first. Recheck the complete original
// identity, expiry and content even when a row was found by its numeric ID.
func openDetail(parent *model.OpenFlareAccessLog, rows []m.RequestDetail) (*m.RequestProjection, error) {
	if len(rows) != 1 {
		return nil, ErrRequestDetailUnavailable
	}
	r := &rows[0]
	if r.AccessLogID != parent.ID || !r.LoggedAt.Equal(parent.LoggedAt) || r.NodeID != parent.NodeID || r.RequestID != parent.RequestID ||
		r.SiteRouteID != parent.SiteRouteID || r.SiteReleaseSequence != parent.SiteReleaseSequence || r.SitePayloadChecksum != parent.SitePayloadChecksum {
		return nil, ErrRequestDetailUnavailable
	}
	if r.ExpiresAtUnixUs <= time.Now().UnixMicro() {
		return nil, ErrRequestDetailExpired
	}
	plaintext, err := openDetailProjection(r)
	if err != nil {
		return nil, ErrRequestDetailUnavailable
	}
	p, ok := validProjection(plaintext)
	if !ok {
		return nil, ErrRequestDetailUnavailable
	}
	p.ExpiresAtUnixUs = r.ExpiresAtUnixUs
	return p, nil
}

func (s *gormLogStore) CheckRequestDetailsEmpty(ctx context.Context) error {
	now := time.Now().UnixMicro()
	var live, expired uint64
	if err := s.db.WithContext(ctx).Raw(checkDetailsSQL, now, now).Row().Scan(&live, &expired); err != nil {
		return err
	}
	return detailPresence(live, expired)
}

func detailPresence(live, expired uint64) error {
	if live != 0 || expired != 0 {
		return fmt.Errorf("%w: live=%t, expired=%t", ErrRequestDetailsPending, live != 0, expired != 0)
	}
	return nil
}

func (s *gormLogStore) BatchInsertRequestDetails(ctx context.Context, rows []m.RequestDetail) error {
	if len(rows) == 0 {
		return nil
	}
	if err := s.ensureWritable(ctx); err != nil {
		return err
	}
	sealed, err := prepareDetailsForStorage(rows)
	if err != nil {
		return err
	}
	conn := s.db.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard})
	if conn.Create(&sealed).Error != nil {
		return ErrRequestDetailUnavailable
	}
	return nil
}

func (s *gormLogStore) OpenRequestDetail(ctx context.Context, parent *model.OpenFlareAccessLog) (*m.RequestProjection, error) {
	if !detailEligible(parent) {
		return nil, ErrRequestDetailUnavailable
	}
	var rows []m.RequestDetail
	err := s.db.WithContext(ctx).Select(detailColumns, time.Now().UnixMicro()).
		Where("access_log_id = ? AND logged_at = ?", parent.ID, parent.LoggedAt.UTC()).
		Limit(detailUniquenessLimit).Find(&rows).Error
	if err != nil {
		return nil, ErrRequestDetailUnavailable
	}
	return openDetail(parent, rows)
}

func (s *gormLogStore) DeleteExpiredRequestDetails(ctx context.Context, now time.Time) (int64, error) {
	if err := s.ensureWritable(ctx); err != nil {
		return 0, err
	}
	result := s.db.WithContext(ctx).Where("expires_at_unix_us <= ?", now.UnixMicro()).Delete(&m.RequestDetail{})
	return result.RowsAffected, result.Error
}
