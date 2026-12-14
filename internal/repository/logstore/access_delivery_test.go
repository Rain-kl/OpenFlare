// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func deliveryFixture(node string) (logstore.AccessDelivery, []m.NodeAccessLog) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	d := logstore.AccessDelivery{NodeID: node, BatchID: strings.Repeat("a", 32), Digest: strings.Repeat("b", 64), IssuedAt: now.Unix(), ItemCount: 2}
	rows := []m.NodeAccessLog{{NodeID: node, Host: "test.example", Path: "/one", LoggedAt: now, StatusCode: 200, RequestID: strings.Repeat("1", 32)},
		{NodeID: node, Host: "test.example", Path: "/two", LoggedAt: now, StatusCode: 200, RequestID: strings.Repeat("2", 32)}}
	return d, rows
}

func checkOptionalDetails(t *testing.T, store logstore.AccessLogStore, node string) {
	t.Helper()
	ctx := t.Context()
	d, rows := deliveryFixture(node + "-optional")
	r := &rows[0]
	r.WAFAction = "observed"
	r.DetailState = "collected"
	r.SiteRouteID = 42
	r.SiteReleaseSequence = 2
	r.SitePayloadChecksum = strings.Repeat("b", 64)
	body := `{"page":"73"}`
	p := m.RequestProjection{Headers: []m.ProjectedHeader{{Name: "cookie"}}, BodyState: "projected", Body: &body}
	original, err := json.Marshal(rows)
	require.NoError(t, err)
	expiry := r.LoggedAt.Add(time.Hour)
	detail := &m.PendingRequestDetail{Projection: p.Canonical(), ExpiresAtUnixUs: expiry.UnixMicro()}
	r.PendingDetail = detail
	encoded, err := json.Marshal(rows)
	require.NoError(t, err)
	require.Equal(t, original, encoded)
	rows[1].PendingDetail = detail // ineligible sibling
	require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))
	require.Nil(t, r.PendingDetail)
	require.Nil(t, rows[1].PendingDetail)
	hits, err := store.List(ctx, model.OpenFlareAccessLogQuery{NodeID: d.NodeID, RequestID: r.RequestID})
	require.NoError(t, err)
	require.Len(t, hits, 1)
	parent := hits[0]
	require.Nil(t, parent.PendingDetail)
	got, err := store.OpenRequestDetail(ctx, parent)
	require.NoError(t, err)
	require.Equal(t, expiry.UnixMicro(), got.ExpiresAtUnixUs)
	require.Equal(t, body, *got.Body)
	count, err := store.DeleteExpiredRequestDetails(ctx, expiry)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	// A lost ACK or retry with a later deadline must not revive details.
	r.PendingDetail = &m.PendingRequestDetail{Projection: p.Canonical(), ExpiresAtUnixUs: expiry.Add(time.Hour).UnixMicro()}
	require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))
	require.NoError(t, store.CheckRequestDetailsEmpty(ctx))
	// A rejected attachment leaves a fully committed, independently readable receipt.
	d.BatchID = strings.Repeat("d", 32)
	r.ID, rows[1].ID = 0, 0
	r.RequestID = strings.Repeat("c", 32)
	rows[1].RequestID = strings.Repeat("d", 32)
	r.PendingDetail = &m.PendingRequestDetail{Projection: "invalid", ExpiresAtUnixUs: expiry.UnixMicro()}
	require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))
	ack, err := logstore.AccessDeliveryCommitted(ctx, d)
	require.NoError(t, err)
	require.True(t, ack)
	require.NoError(t, store.CheckRequestDetailsEmpty(ctx))
	total, _, _, err := store.Count(ctx, model.OpenFlareAccessLogQuery{NodeID: d.NodeID})
	require.NoError(t, err)
	require.EqualValues(t, 4, total)
}

func checkDeliveryReplay(t *testing.T, target, node string) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, target))
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDBMigration, ""))
	st, err := logstore.BuildForMigration(ctx, target)
	require.NoError(t, err)
	d, rows := deliveryFixture(node)
	const pathLimit = 256
	rows[1].Path = "/catalog/" + strings.Repeat("a", pathLimit)
	signals := logstore.NewRequestSignals(1)
	logstore.SetAccessLogHooks(logstore.AccessLogHooks{CommittedRequests: signals})
	defer logstore.SetAccessLogHooks(logstore.AccessLogHooks{})
	now := rows[0].LoggedAt.Truncate(time.Millisecond).Add(456 * time.Microsecond)
	for i := range rows {
		r := &rows[i]
		r.LoggedAt = now
		r.StatusCode = 429
		r.StartedAtUnixUs = now.UnixMicro() - 20
		r.SiteRouteID, r.SiteReleaseSequence, r.SitePayloadChecksum = 91, 2, d.Digest
		r.ClientIPSource, r.PeerAddr, r.RemoteAddr = "peer", "192.0.2.11", "192.0.2.11"
	}
	rows[1].ClientIPSource, rows[1].PeerAddr = "trusted_proxy", "192.0.2.100"
	require.NoError(t, st.AccessLogs.EnsurePartitions(ctx, now, now))
	committed, err := logstore.AccessDeliveryCommitted(ctx, d)
	require.NoError(t, err)
	require.False(t, committed)
	// A malformed last row must leave neither a committed receipt nor a
	// pending reservation that would force the corrected batch into readback.
	rows[1].DetectionCount = 1
	require.ErrorContains(t, logstore.CommitAccessDelivery(ctx, d, rows), "inconsistent request security events")
	committed, err = logstore.AccessDeliveryCommitted(ctx, d)
	require.NoError(t, err)
	require.False(t, committed)
	rows[1].DetectionCount = 0
	require.NoError(t, logstore.BeginMigration(ctx))
	require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, d, rows), logstore.ErrMigrating)
	require.Empty(t, signals.Input())
	require.NoError(t, logstore.FinishMigration(ctx, ""))
	require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))
	// No consumer: the first signal is buffered and the second dropped.
	require.Len(t, signals.Input(), 1)
	require.Equal(t, rows[0].RequestID, (<-signals.Input()).RequestID)
	require.EqualValues(t, 1, signals.Dropped())
	// The same two requests must remain distinct when read back for assessment.
	// Equal timestamps order by descending ID; only a bounded path prefix is needed.
	page, _, err := st.AccessLogs.AssessmentRequests(ctx, []string{rows[0].RemoteAddr}, rows[1].ID, now, true)
	require.NoError(t, err)
	require.Len(t, page, len(rows))
	for i, got := range page {
		want := rows[len(rows)-1-i]
		want.Path = want.Path[:min(len(want.Path), pathLimit)]
		want.PeerAddr, want.CreatedAt = "", time.Time{}
		require.Equal(t, want, got)
	}
	counts, err := st.AccessLogs.AssessmentRequestCounts(ctx, []string{rows[0].RemoteAddr}, rows[1].ID, now)
	require.NoError(t, err)
	require.Equal(t, map[string]uint64{rows[0].RemoteAddr: 2}, counts)
	// Moving the inclusive lower bound by one microsecond must also drop
	// the source and its high-water mark, not just the page contents.
	since := now.Add(time.Microsecond)
	high, totalSources, err := st.AccessLogs.AssessmentWindow(ctx, rows[0].ID, since)
	require.NoError(t, err)
	require.Zero(t, high)
	require.Zero(t, totalSources)
	ips, err := st.AccessLogs.AssessmentSources(ctx, rows[0].ID, rows[1].ID, "", since)
	require.NoError(t, err)
	require.Empty(t, ips)
	counts, err = st.AccessLogs.AssessmentRequestCounts(ctx, []string{rows[0].RemoteAddr}, rows[1].ID, since)
	require.NoError(t, err)
	require.Empty(t, counts)
	page, _, err = st.AccessLogs.AssessmentRequests(ctx, []string{rows[0].RemoteAddr}, rows[1].ID, since, true)
	require.NoError(t, err)
	require.Empty(t, page)
	// Lose the ACK. A new queue admission may have different generated row IDs.
	rows[0].ID, rows[1].ID = 0, 0
	require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))
	committed, err = logstore.AccessDeliveryCommitted(ctx, d)
	require.NoError(t, err)
	require.True(t, committed)
	other := d
	other.Digest = strings.Repeat("c", 64)
	require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, other, rows), logstore.ErrDeliveryConflict)
	require.Empty(t, signals.Input())
	require.EqualValues(t, 1, signals.Dropped())
	_, err = logstore.AccessDeliveryCommitted(ctx, other)
	require.ErrorIs(t, err, logstore.ErrDeliveryConflict)
	total, _, _, err := st.AccessLogs.Count(ctx, model.OpenFlareAccessLogQuery{NodeID: d.NodeID})
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	hours, err := st.Observability.ListAccessLogHourly(ctx, d.NodeID, now.Add(-time.Hour))
	require.NoError(t, err)
	require.Len(t, hours, 1)
	require.EqualValues(t, 2, hours[0].RequestCount)
	checkOptionalDetails(t, st.AccessLogs, node)
	checkPresetDelivery(t, st.AccessLogs, node)
	require.NoError(t, logstore.BeginMigration(ctx))
	require.NoError(t, logstore.FinishMigration(ctx, ""))
}

func TestAccessDelivery(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		ctx := t.Context()
		checkDeliveryReplay(t, dialect, "test-relational")
		d, rows := deliveryFixture("other-node")
		// A failed second row must also roll back the receipt and first row.
		rows[1].ClientIPSource = "invalid"
		require.Error(t, logstore.CommitAccessDelivery(ctx, d, rows))
		committed, err := logstore.AccessDeliveryCommitted(ctx, d)
		require.NoError(t, err)
		require.False(t, committed)
		var n int64
		require.NoError(t, conn.Model(&m.NodeAccessLog{}).Where("node_id=?", d.NodeID).Count(&n).Error)
		require.Zero(t, n)
		rows[1].ClientIPSource = ""
		require.Error(t, db.WithinTx(ctx, func(inner context.Context) error { return logstore.CommitAccessDelivery(inner, d, rows) }))
		results := make(chan error, 4)
		for range cap(results) {
			go func() { results <- logstore.CommitAccessDelivery(ctx, d, append([]m.NodeAccessLog(nil), rows...)) }()
		}
		for range cap(results) {
			require.NoError(t, <-results)
		}
		require.NoError(t, conn.Model(&m.NodeAccessLog{}).Where("node_id=?", d.NodeID).Count(&n).Error)
		require.EqualValues(t, 2, n)
		d.IssuedAt -= 9 * 24 * 3600
		require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, d, rows), logstore.ErrDeliveryConflict)
		d.BatchID = strings.Repeat("f", 32)
		require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, d, rows), logstore.ErrDeliveryExpired)
		_, err = logstore.AccessDeliveryCommitted(ctx, d)
		require.ErrorIs(t, err, logstore.ErrDeliveryExpired)
	})
}

func TestAssessmentSourceSweep(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		ctx := t.Context()
		st, err := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, err)
		since := time.Now().UTC().Truncate(time.Microsecond)
		want := make([]string, 130)
		logs := make([]m.NodeAccessLog, len(want))
		for i := range want {
			want[i] = fmt.Sprintf("2001:db8::%04x", i+1)
			logs[i] = m.NodeAccessLog{ID: uint64(i + 1), NodeID: "edge", RemoteAddr: want[i], LoggedAt: since}
		}
		logs = append(logs,
			m.NodeAccessLog{ID: 131, NodeID: "edge", RemoteAddr: want[0], LoggedAt: since},
			m.NodeAccessLog{ID: 132, NodeID: "edge", RemoteAddr: "192.0.2.1", LoggedAt: since.Add(-time.Microsecond)},
			m.NodeAccessLog{ID: 133, NodeID: "edge", RemoteAddr: "192.0.2.2", LoggedAt: since},
		)
		require.NoError(t, st.AccessLogs.BatchInsertNodeAccessLogs(ctx, logs))
		if dialect == "sqlite" {
			require.NoError(t, conn.Exec("ANALYZE of_node_access_logs").Error)
		}

		first, err := st.AccessLogs.AssessmentSources(ctx, 0, 132, "", since)
		require.NoError(t, err)
		require.Equal(t, want[:128], first)
		last, err := st.AccessLogs.AssessmentSources(ctx, 0, 132, first[127], since)
		require.NoError(t, err)
		require.Equal(t, want[128:], last)
		increment, err := st.AccessLogs.AssessmentSources(ctx, 129, 132, "", since)
		require.NoError(t, err)
		require.Equal(t, []string{want[0], want[129]}, increment)
	})
}

func TestAssessmentRequestLookahead(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		ctx := t.Context()
		st, err := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, err)
		const limit = logstore.AssessmentRequestLimit
		now := time.Now().UTC().Truncate(time.Microsecond)
		ips := []string{"192.0.2.8", "::ffff:192.0.2.8"}
		logs := make([]m.NodeAccessLog, limit+1)
		for i := range logs {
			logs[i] = m.NodeAccessLog{ID: uint64(i + 1), NodeID: "edge", RemoteAddr: ips[0], LoggedAt: now}
		}
		require.NoError(t, st.AccessLogs.BatchInsertNodeAccessLogs(ctx, logs))

		// One extra row asks the worker to split the page. A single source
		// keeps the newest rows, with id breaking the equal-time tie.
		page, truncated, err := st.AccessLogs.AssessmentRequests(ctx, ips, limit, now, false)
		require.NoError(t, err)
		require.Len(t, page, limit)
		require.False(t, truncated)
		require.EqualValues(t, 1, page[limit-1].ID)
		_, _, err = st.AccessLogs.AssessmentRequests(ctx, ips, limit+1, now, false)
		require.ErrorIs(t, err, logstore.ErrAssessmentPageFull)
		page, truncated, err = st.AccessLogs.AssessmentRequests(ctx, ips, limit+1, now, true)
		require.NoError(t, err)
		require.Len(t, page, limit)
		require.EqualValues(t, limit+1, page[0].ID)
		require.True(t, truncated)
		require.EqualValues(t, 2, page[limit-1].ID)
	})
}

// The same proof must survive the first-commit signal, delayed reads and lost ACKs.
func checkPresetDelivery(t *testing.T, store logstore.AccessLogStore, node string) {
	t.Helper()
	ctx := t.Context()
	d, rows := deliveryFixture(node + "-preset")
	proofs := []*bool{nil, new(true)}
	now := rows[0].LoggedAt
	for i := range rows {
		r := &rows[i]
		r.RemoteAddr, r.PeerAddr, r.ClientIPSource = "192.0.2.98", "192.0.2.98", "peer"
		r.StartedAtUnixUs = now.UnixMicro()
		r.SiteRouteID, r.SiteReleaseSequence, r.SitePayloadChecksum = 7, 2, d.Digest
		r.WAFAction, r.StatusCode, r.DetectionCount = "blocked", 403, 1
		r.SecurityEvents = []m.RequestSecurityEvent{{EventID: fmt.Sprintf("%032x", now.UnixNano()+int64(i)), RuleID: new(uint32(71)), RuleLevel: "balanced", Reason: "attack_protection", EffectiveAttackRule: proofs[i]}}
	}
	signals := logstore.NewRequestSignals(4)
	logstore.SetAccessLogHooks(logstore.AccessLogHooks{CommittedRequests: signals})
	defer logstore.SetAccessLogHooks(logstore.AccessLogHooks{})
	require.NoError(t, store.EnsurePartitions(ctx, now, now))
	require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))
	require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))
	require.Len(t, signals.Input(), 2)
	live := map[string]logstore.RequestSignal{}
	for _, r := range rows {
		s := <-signals.Input()
		require.Equal(t, r.RequestID, s.RequestID)
		require.Equal(t, r.SecurityEvents[0].EffectiveAttackRule != nil, s.AttackRule)
		live[s.RequestID] = s
	}
	page, _, err := store.AssessmentRequests(ctx, []string{rows[0].RemoteAddr}, rows[1].ID, now, true)
	require.NoError(t, err)
	require.Len(t, page, 2)
	for i := range page {
		s, ok := logstore.ProjectRequest(&page[i])
		require.True(t, ok)
		require.Equal(t, live[s.RequestID], s)
		require.Equal(t, proofs[1-i], page[i].SecurityEvents[0].EffectiveAttackRule)
		require.Empty(t, page[i].WAFAudit)
	}
}
