//go:build live_ch

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAccessDeliveryInsertWaitLiveCH(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	openCHWithShortInsertWait(t)
	ctx := t.Context()
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, "clickhouse"))
	d, rows := deliveryFixture("fixed-batch")
	rows[0].DetectionCount = 1
	rows[0].SecurityEvents = []m.RequestSecurityEvent{{EventID: primaryEvent, Reason: "policy"}}

	require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))
	committed, err := logstore.AccessDeliveryCommitted(ctx, d)
	require.NoError(t, err)
	require.True(t, committed)
	st, err := logstore.Active(ctx)
	require.NoError(t, err)
	found, err := st.AccessLogs.List(ctx, model.OpenFlareAccessLogQuery{NodeID: d.NodeID, RequestID: rows[0].RequestID})
	require.NoError(t, err)
	require.Len(t, found, 1)
	require.Len(t, found[0].SecurityEvents, 1)
	require.Equal(t, primaryEvent, found[0].SecurityEvents[0].EventID)
}

func TestAccessDeliveryLiveCH(t *testing.T) {
	ch := testdb.OpenMigratedClickHouse(t)
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		ctx := t.Context()
		checkDeliveryReplay(t, "clickhouse", "confirmed-"+dialect)
		checkOfflineRepair(t, ch, conn, dialect)
		checkUncertainAccess(t, ch, conn, dialect)
		d, rows := deliveryFixture("partial-" + dialect)
		rows[0].DetectionCount = 1
		eventID := primaryEvent
		if dialect == "postgres" {
			eventID = secondaryEvent
		}
		rows[0].SecurityEvents = []m.RequestSecurityEvent{{EventID: eventID, Reason: "policy"}}
		rows[1].ClientIPSource = "invalid"
		require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, d, rows), logstore.ErrRequestCommitUnknown)
		_, err := logstore.AccessDeliveryCommitted(ctx, d)
		require.ErrorIs(t, err, logstore.ErrRequestCommitUnknown)
		err = logstore.CommitAccessDelivery(ctx, d, rows)
		require.ErrorIs(t, err, logstore.ErrRequestCommitUnknown)
		require.ErrorIs(t, err, logstore.ErrDeliveryPartial)
		rows[0].ID, rows[1].ID = 0, 0
		require.ErrorIs(t, logstore.ReconcileAccessDelivery(ctx, d, rows), logstore.ErrDeliveryPartial)
		// A matching event ID on an unrelated parent is not a partial match.
		require.NoError(t, ch.Exec(ctx, "INSERT INTO of_request_security_events SELECT * REPLACE(access_log_id + 1 AS access_log_id) FROM of_request_security_events WHERE node_id=?", d.NodeID))
		require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, d, rows), logstore.ErrDeliveryConflict)
		require.ErrorIs(t, logstore.BeginMigration(ctx), logstore.ErrRequestCommitUnknown)
		var n uint64
		require.NoError(t, ch.QueryRow(ctx, "SELECT count(*) FROM of_request_security_events WHERE node_id=?", d.NodeID).Scan(&n))
		require.EqualValues(t, 2, n)
		require.NoError(t, ch.QueryRow(ctx, "SELECT count(*) FROM of_node_access_logs WHERE node_id=?", d.NodeID).Scan(&n))
		require.Zero(t, n)
		var state model.SystemConfig
		require.NoError(t, conn.Take(&state, "key=?", model.ConfigKeyLogDBMigration).Error)
		require.Empty(t, state.Value)
		var current model.SystemConfig
		require.NoError(t, conn.Take(&current, "key=?", model.ConfigKeyLogDatabase).Error)
		require.Equal(t, "clickhouse", current.Value)
	})
}

func checkOfflineRepair(t *testing.T, ch clickhouse.Conn, conn *gorm.DB, dialect string) {
	t.Helper()
	ctx := t.Context()
	require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogRetentionDaysClickHouse, "3"))
	target, err := logstore.BuildForMigration(ctx, "clickhouse")
	require.NoError(t, err)
	var origin string
	require.NoError(t, ch.QueryRow(ctx, "SELECT origin FROM of_access_hour_store").Scan(&origin))
	for i := range 2 {
		d, rows := deliveryFixture(fmt.Sprintf("repair-%d-%s", i, dialect))
		base := uint64(8000 + 10*i)
		if dialect == "postgres" {
			base += 100
		}
		rows[0].ID, rows[1].ID = base+1, base+2
		rows[1].DetectionCount = 1
		rows[1].SecurityEvents = []m.RequestSecurityEvent{{EventID: fmt.Sprintf("%032x", base), Reason: "policy"}}
		hash := sha256.New()
		projection := json.NewEncoder(hash)
		projection.SetEscapeHTML(false)
		records := make([]*model.OpenFlareAccessLog, len(rows))
		for j, row := range rows {
			require.NoError(t, projection.Encode(row))
			records[j] = &model.OpenFlareAccessLog{NodeID: row.NodeID, RequestID: row.RequestID, Host: row.Host, Path: row.Path, LoggedAt: row.LoggedAt, StatusCode: int(row.StatusCode), DetectionCount: row.DetectionCount, SecurityEvents: row.SecurityEvents}
		}
		manifest := fmt.Sprintf(`{"origin":"%s","ids":[%d,%d],"projection":"%x"}`, origin, rows[0].ID, rows[1].ID, hash.Sum(nil))
		require.NoError(t, conn.Exec("INSERT INTO w_access_delivery_receipts(node_id,batch_id,digest,issued_at,item_count,pending_ids) VALUES(?,?,?,?,?,?)", d.NodeID, d.BatchID, d.Digest, d.IssuedAt, d.ItemCount, manifest).Error)
		require.NoError(t, target.AccessLogs.BatchInsertNodeAccessLogs(ctx, rows[:i]))
		records[1].Region = "other"
		_, err = logstore.RepairAccessDelivery(ctx, d, records, [32]byte{1}, "")
		require.ErrorIs(t, err, logstore.ErrDeliveryConflict)
		records[1].Region = ""
		preview, err := logstore.RepairAccessDelivery(ctx, d, records, [32]byte{1}, "")
		require.NoError(t, err)
		require.Equal(t, 2-i, preview.MissingRequests)
		require.Equal(t, 1, preview.MissingEvents)
		require.Equal(t, 1, preview.Events)
		_, err = logstore.RepairAccessDelivery(ctx, d, records, [32]byte{2}, preview.Fingerprint)
		require.ErrorIs(t, err, logstore.ErrDeliveryConflict)
		_, err = logstore.AccessDeliveryCommitted(ctx, d)
		require.ErrorIs(t, err, logstore.ErrRequestCommitUnknown)
		var n uint64
		require.NoError(t, ch.QueryRow(ctx, "SELECT count() FROM of_node_access_logs WHERE node_id=?", d.NodeID).Scan(&n))
		require.EqualValues(t, i, n)
		_, err = logstore.RepairAccessDelivery(ctx, d, records, [32]byte{1}, preview.Fingerprint)
		require.NoError(t, err)
		_, err = logstore.RepairAccessDelivery(ctx, d, records, [32]byte{1}, preview.Fingerprint)
		require.ErrorIs(t, err, logstore.ErrDeliveryConflict)
		require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))
		require.NoError(t, ch.QueryRow(ctx, "SELECT count() FROM of_node_access_logs WHERE node_id=?", d.NodeID).Scan(&n))
		require.EqualValues(t, 2, n)
		require.NoError(t, ch.QueryRow(ctx, "SELECT count() FROM of_request_security_events WHERE node_id=?", d.NodeID).Scan(&n))
		require.EqualValues(t, 1, n)
		require.NoError(t, ch.QueryRow(ctx, "SELECT accurateCast(sum(request_count),'UInt64') FROM of_access_log_hourly WHERE node_id=?", d.NodeID).Scan(&n))
		require.EqualValues(t, 2, n)
	}
}

func checkUncertainAccess(t *testing.T, ch clickhouse.Conn, conn *gorm.DB, dialect string) {
	t.Helper()
	ctx := t.Context()
	d, rows := deliveryFixture("recover-" + dialect)
	rows[0].DetectionCount = 1
	rows[0].SecurityEvents = []m.RequestSecurityEvent{{EventID: strings.Repeat("7", 32), Reason: "policy"}}
	if dialect == "postgres" {
		rows[0].SecurityEvents[0] = m.RequestSecurityEvent{EventID: strings.Repeat("8", 32), Reason: "attack_protection", RuleID: new(uint32(71)), RuleLevel: "strict", EffectiveAttackRule: new(true)}
		rows[0].WAFAction, rows[0].StatusCode = "blocked", 403
	}
	rows[1].StatusCode = 501
	rows[1].BytesSent = 25
	rows[1].RequestLength = 31
	// Interrupt the actual primary update after both native writes. Keep the
	// real durable reservation rather than reconstructing one from request IDs.
	const failName = "test:interrupt_access_receipt"
	updates := conn.Callback().Update()
	require.NoError(t, updates.Before("gorm:update").Register(failName, func(tx *gorm.DB) {
		if tx.Statement.Table == "w_access_delivery_receipts" {
			_ = tx.AddError(errors.New("test interruption after external insert"))
		}
	}))
	err := logstore.CommitAccessDelivery(ctx, d, rows)
	require.NoError(t, updates.Remove(failName))
	require.ErrorIs(t, err, logstore.ErrRequestCommitUnknown)
	var manifest string
	require.NoError(t, conn.Raw("SELECT pending_ids FROM w_access_delivery_receipts WHERE node_id=?", d.NodeID).Scan(&manifest).Error)
	var origin string
	require.NoError(t, ch.QueryRow(ctx, "SELECT origin FROM of_access_hour_store").Scan(&origin))
	require.Contains(t, manifest, origin)
	require.Contains(t, manifest, `"projection":`)
	other := strings.Replace(manifest, origin, strings.Repeat("0", 32), 1)
	setReservation := func(s string) {
		require.NoError(t, conn.Exec("UPDATE w_access_delivery_receipts SET pending_ids=? WHERE node_id=?", s, d.NodeID).Error)
	}
	setReservation(other)
	require.ErrorIs(t, logstore.ReconcileAccessDelivery(ctx, d, rows), logstore.ErrDeliveryConflict)
	setReservation("{ }")
	require.ErrorIs(t, logstore.ReconcileAccessDelivery(ctx, d, rows), logstore.ErrDeliveryConflict)
	require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, d, rows), logstore.ErrRequestCommitUnknown)
	setReservation(manifest)
	rows[0].Region = "changed"
	require.ErrorIs(t, logstore.ReconcileAccessDelivery(ctx, d, rows), logstore.ErrDeliveryConflict)
	rows[0].Region = ""
	event := &rows[0].SecurityEvents[0]
	original := *event
	if original.EffectiveAttackRule == nil {
		event.EffectiveAttackRule = new(true)
	} else {
		event.EffectiveAttackRule = nil
	}
	require.ErrorIs(t, logstore.ReconcileAccessDelivery(ctx, d, rows), logstore.ErrDeliveryConflict)
	*event = original
	rows[0].SecurityEvents[0].Reason = "changed"
	require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, d, rows), logstore.ErrDeliveryConflict)
	*event = original
	rows[1].Path = "/changed"
	require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, d, rows), logstore.ErrDeliveryConflict)
	rows[1].Path = "/two"
	checkRebuiltReadback(t, d, rows)
	require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))
	require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))
	committed, err := logstore.AccessDeliveryCommitted(ctx, d)
	require.NoError(t, err)
	require.True(t, committed)
	var n uint64
	for q, want := range map[string]int{
		"SELECT count(*) FROM of_node_access_logs WHERE node_id=?":                                   2,
		"SELECT count(*) FROM of_request_security_events WHERE node_id=?":                            1,
		"SELECT accurateCast(sum(request_count),'UInt64') FROM of_access_log_hourly WHERE node_id=?": 2,
	} {
		require.NoError(t, ch.QueryRow(ctx, q, d.NodeID).Scan(&n))
		require.EqualValues(t, want, n)
	}
	// A matching parent set is insufficient if the owned counters diverge.
	require.NoError(t, ch.Exec(ctx, "INSERT INTO of_access_log_hourly SELECT * FROM of_access_log_hourly WHERE node_id=?", d.NodeID))
	setReservation(manifest)
	require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, d, rows), logstore.ErrDeliveryConflict)
	require.ErrorIs(t, logstore.BeginMigration(ctx), logstore.ErrRequestCommitUnknown)
	// A reservation that reached neither native table may not be retried.
	d, rows = deliveryFixture("missing-" + dialect)
	rows[1].ClientIPSource = "invalid"
	require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, d, rows), logstore.ErrRequestCommitUnknown)
	require.ErrorIs(t, logstore.CommitAccessDelivery(ctx, d, rows), logstore.ErrDeliveryMissing)
	rows[0].ID, rows[1].ID = 0, 0
	require.ErrorIs(t, logstore.ReconcileAccessDelivery(ctx, d, rows), logstore.ErrDeliveryMissing)
	rows[1].SiteRouteID = 7
	require.ErrorIs(t, logstore.ReconcileAccessDelivery(ctx, d, rows), logstore.ErrDeliveryConflict)
	require.NoError(t, ch.QueryRow(ctx, "SELECT count(*) FROM of_node_access_logs WHERE node_id=?", d.NodeID).Scan(&n))
	require.Zero(t, n)
}

func checkRebuiltReadback(t *testing.T, d logstore.AccessDelivery, original []m.NodeAccessLog) {
	t.Helper()
	ctx := t.Context()
	var rebuilt []m.NodeAccessLog
	logstore.SetAccessLogHooks(logstore.AccessLogHooks{
		QueueAccessDelivery: func(context.Context, logstore.AccessDelivery, []m.NodeAccessLog) error {
			t.Fatal("pending reservation must never return to insert path")
			return nil
		},
		QueueAccessReadback: func(_ context.Context, delivery logstore.AccessDelivery, rows []m.NodeAccessLog) error {
			require.Equal(t, d, delivery)
			rebuilt = rows
			return nil
		},
	})
	defer logstore.SetAccessLogHooks(logstore.AccessLogHooks{})
	// Simulate loss of all local generated IDs. Only the authenticated
	// Edge facts and the primary reservation survive the process restart.
	build := func(readback bool) ([]*model.OpenFlareAccessLog, error) {
		require.True(t, readback)
		records := make([]*model.OpenFlareAccessLog, len(original))
		for i, r := range original {
			records[i] = &model.OpenFlareAccessLog{NodeID: r.NodeID, RequestID: r.RequestID, LoggedAt: r.LoggedAt, Host: r.Host, Path: r.Path,
				WAFAction: r.WAFAction, StatusCode: int(r.StatusCode), BytesSent: int64(r.BytesSent), RequestLength: int64(r.RequestLength), DetectionCount: r.DetectionCount, SecurityEvents: r.SecurityEvents}
		}
		return records, nil
	}
	altered := d
	altered.Digest = strings.Repeat("e", 64)
	ack, err := logstore.SubmitAccessDelivery(ctx, altered, build)
	require.ErrorIs(t, err, logstore.ErrDeliveryConflict)
	require.False(t, ack)
	require.Nil(t, rebuilt)
	ack, err = logstore.SubmitAccessDelivery(ctx, d, build)
	require.NoError(t, err)
	require.False(t, ack)
	require.Len(t, rebuilt, len(original))
	require.Zero(t, rebuilt[0].ID)
	require.NoError(t, logstore.ReconcileAccessDelivery(ctx, d, rebuilt))
	require.Equal(t, original[0].ID, rebuilt[0].ID)
	ack, err = logstore.SubmitAccessDelivery(ctx, d, func(bool) ([]*model.OpenFlareAccessLog, error) {
		t.Fatal("acknowledged replay must not rebuild")
		return nil, nil
	})
	require.NoError(t, err)
	require.True(t, ack)
}

func TestRequestDetailsLiveCH(t *testing.T) {
	ch := testdb.OpenMigratedClickHouse(t)
	store, err := logstore.BuildForMigration(t.Context(), "clickhouse")
	require.NoError(t, err)
	exerciseDetails(t, store.AccessLogs, func(d m.RequestDetail) {
		batch, err := ch.PrepareBatch(t.Context(), d.BatchInsertSQL())
		require.NoError(t, err)
		require.NoError(t, batch.Append(d.AccessLogID, d.LoggedAt, d.RequestID, d.NodeID, d.SiteRouteID, d.SiteReleaseSequence, d.SitePayloadChecksum, d.ExpiresAtUnixUs, d.Projection))
		require.NoError(t, batch.Send())
	})
}

func TestIPProfileStatsLiveCH(t *testing.T) {
	testdb.OpenMigratedClickHouse(t)
	store, err := logstore.BuildForMigration(t.Context(), "clickhouse")
	require.NoError(t, err)
	exerciseIPProfileStats(t, store.AccessLogs)
}

func TestIPProfileRangesLiveCH(t *testing.T) {
	testdb.OpenMigratedClickHouse(t)
	store, err := logstore.BuildForMigration(t.Context(), "clickhouse")
	require.NoError(t, err)
	exerciseRequestRange(t, store.AccessLogs)
}

func TestSecurityIncidentsLiveCH(t *testing.T) {
	testdb.OpenMigratedClickHouse(t)
	store, err := logstore.BuildForMigration(t.Context(), "clickhouse")
	require.NoError(t, err)
	exerciseSecurityIncidents(t, store.AccessLogs)
}

func TestAccessRequestContextLiveCH(t *testing.T) {
	ch := testdb.OpenMigratedClickHouse(t)
	store, err := logstore.BuildForMigration(t.Context(), "clickhouse")
	require.NoError(t, err)
	exerciseRequestContext(t, store.AccessLogs)
	plan, err := ch.Query(t.Context(), "EXPLAIN indexes=1 "+eventPlanSQL, secondaryEvent)
	require.NoError(t, err)
	var lines []string
	for plan.Next() {
		var line string
		require.NoError(t, plan.Scan(&line))
		lines = append(lines, line)
	}
	require.NoError(t, plan.Err())
	require.NoError(t, plan.Close())
	require.Contains(t, strings.Join(lines, " "), "PrimaryKey")
	require.Contains(t, strings.Join(lines, " "), "event_id")
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		ctx := t.Context()
		target, err := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, err)
		require.NoError(t, logstore.BeginMigration(ctx))
		original, err := store.AccessLogs.ListForMigration(ctx, 100, 2)
		require.NoError(t, err)
		require.Len(t, original, 2)
		require.NoError(t, target.AccessLogs.EnsurePartitions(ctx, original[0].LoggedAt, original[1].LoggedAt))
		require.NoError(t, target.AccessLogs.ImportNodeAccessLogs(ctx, original))
		exported, err := target.AccessLogs.ListForMigration(ctx, 100, 2)
		require.NoError(t, err)
		require.Equal(t, original, exported)
		// This isolated test database becomes the empty destination for the
		// reverse transfer. Keep all identities unchanged in both directions.
		removed, err := store.AccessLogs.DeleteAll(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, removed)
		event, err := store.AccessLogs.RequestIDByEvent(ctx, primaryEvent)
		require.NoError(t, err)
		require.Empty(t, event)
		require.NoError(t, store.AccessLogs.ImportNodeAccessLogs(ctx, exported))
		var counted uint64
		require.NoError(t, ch.QueryRow(ctx, "SELECT sum(rollup_input) FROM of_node_access_logs").Scan(&counted))
		require.Zero(t, counted, "imported requests must not be counted again")
		restored, err := store.AccessLogs.ListForMigration(ctx, 100, 2)
		require.NoError(t, err)
		require.Equal(t, exported, restored)
		require.NoError(t, logstore.FinishMigration(ctx, ""))
	})
	require.NoError(t, ch.Exec(t.Context(), "DELETE FROM of_request_security_events WHERE event_id = ? SETTINGS lightweight_deletes_sync=1", secondaryEvent))
	require.ErrorContains(t, store.AccessLogs.CheckAccessLogExport(t.Context(), time.Now()), "inconsistent request security events")
	_, err = store.AccessLogs.ListForMigration(t.Context(), 100, 2)
	require.ErrorContains(t, err, "inconsistent request security events")
	checkEventExpiry(t, store.AccessLogs)

	// The evidence can commit even when a later bad parent value fails a
	// database constraint. No access hour can be added by this failed write.
	interrupted := m.NodeAccessLog{ID: 200, RequestID: "cccccccccccccccccccccccccccccccc", NodeID: "interrupted",
		LoggedAt: time.Now().UTC(), ClientIPSource: "invalid", DetectionCount: 1,
		SecurityEvents: []m.RequestSecurityEvent{{EventID: primaryEvent, Reason: "policy"}}}
	err = store.AccessLogs.BatchInsertNodeAccessLogs(t.Context(), []m.NodeAccessLog{interrupted})
	require.ErrorIs(t, err, logstore.ErrRequestCommitUnknown)
	require.ErrorContains(t, store.AccessLogs.CheckAccessLogExport(t.Context(), time.Now()), "inconsistent request security events")
	var n uint64
	require.NoError(t, ch.QueryRow(t.Context(), "SELECT count(*) FROM of_node_access_logs WHERE node_id='interrupted'").Scan(&n))
	require.Zero(t, n)
	require.NoError(t, ch.QueryRow(t.Context(), "SELECT count(*) FROM of_access_log_hourly WHERE node_id='interrupted'").Scan(&n))
	require.Zero(t, n)
}
