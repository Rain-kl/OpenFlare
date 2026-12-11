//go:build live_ch

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore_test

import (
	"context"
	"errors"
	"testing"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// First move an opaque legacy hour without any source raw, then extend just
// the selected store. Its extra 40 bytes must be preserved on a reverse move
// even if the raw import already succeeded and the previous process stopped.
func exerciseLegacyCapacityAncestry(t *testing.T, ch *logstore.Store, h time.Time) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		ctx := t.Context()
		now := h.Add(time.Hour)
		node := "sealed-" + dialect
		key := m.CapacityHourKey{NodeID: node, Hour: h.Unix()}
		rel, e := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, e)
		plan := func(a, b *logstore.Store) *logstore.FrozenCapacityTransfer {
			p, e := logstore.PrepareFrozenCapacityTransfer(ctx, a, b, now)
			require.NoError(t, e)
			t.Cleanup(func() { require.NoError(t, p.Close()) })
			return p
		}
		out := plan(ch, rel)
		require.NoError(t, out.ApplyAndVerify(ctx))
		require.NoError(t, out.Close())
		read := func(st *logstore.Store, nbytes, count int64) {
			t.Helper()
			prior := key
			prior.Hour--
			fs, e := st.Observability.ListCapacityFacts(ctx, h.Unix(), &prior, 1)
			require.NoError(t, e)
			require.Len(t, fs, 1)
			require.Equal(t, node, fs[0].NodeID)
			require.Equal(t, m.CapacityLegacyCH, fs[0].SourceAlgorithm)
			require.Equal(t, nbytes, fs[0].NetworkRxBytes)
			require.Equal(t, count, fs[0].CPUUsageCount)
			require.Zero(t, fs[0].MemoryUsageCount)
			public, e := st.Observability.ListMetricHourly(ctx, node, h)
			require.NoError(t, e)
			require.Len(t, public, 1)
			require.Equal(t, nbytes, public[0].NetworkRxBytes)
			base, e := st.Observability.ListLegacyCapacityFacts(ctx, h.Unix(), &prior, 1)
			require.NoError(t, e)
			require.Len(t, base, 1)
			require.EqualValues(t, 105, base[0].NetworkRxBytes)
			require.EqualValues(t, 4, base[0].CPUUsageCount)
		}
		read(ch, 105, 4)
		read(rel, 105, 4)
		rid := uint64(902000)
		if dialect == "postgres" {
			rid += 100
		}
		row := m.NodeMetricSnapshot{ID: rid, NodeID: node, CapturedAt: h.Add(20 * time.Second), NetworkRxBytes: 150}
		require.NoError(t, rel.Observability.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{row}))
		// Equal 105-byte reports used to bypass all checks on a newly forged
		// covered marker. Neither a fresh plan, a fold, nor a prepared replay
		// may endorse this impossible 150, even when it is the sole local hour.
		rollbackCoverage := errors.New("rollback inconsistent fixture")
		e = db.WithinTx(ctx, func(tx context.Context) error {
			bad, e := logstore.BuildForMigration(tx, dialect)
			require.NoError(t, e)
			// Distinguish "rejected after prune" from a genuinely read-only failure.
			require.NoError(t, db.DB(tx).Exec("DELETE FROM of_node_capacity_retention").Error)
			stale, e := logstore.PrepareFrozenCapacityTransfer(tx, ch, bad, now)
			require.NoError(t, e)
			defer func() { require.NoError(t, stale.Close()) }()
			mark := db.DB(tx).Exec("UPDATE of_node_capacity_samples SET published_revision=1 WHERE node_id=?", node)
			require.NoError(t, mark.Error)
			require.EqualValues(t, 1, mark.RowsAffected)
			for _, pair := range [][2]*logstore.Store{{bad, ch}, {ch, bad}} {
				denied, e := logstore.PrepareFrozenCapacityTransfer(tx, pair[0], pair[1], now)
				require.ErrorContains(t, e, "covered capacity")
				require.Nil(t, denied)
			}
			_, e = bad.Observability.ReadCapacityHourInputs(tx, node, h)
			require.ErrorContains(t, e, "covered capacity")
			require.ErrorContains(t, stale.ApplyAndVerify(tx), "covered capacity")
			var floorRows int64
			require.NoError(t, db.DB(tx).Raw("SELECT count(*) FROM of_node_capacity_retention").Scan(&floorRows).Error)
			require.Zero(t, floorRows)
			for _, tab := range []string{"of_node_capacity_hours", "of_node_capacity_samples", "of_node_metric_snapshots"} {
				require.NoError(t, db.DB(tx).Exec("UPDATE "+tab+" SET node_id=? WHERE node_id=?", node+"-only", node).Error)
			}
			denied, e := logstore.PrepareFrozenCapacityTransfer(tx, bad, ch, now)
			require.ErrorContains(t, e, "covered capacity")
			require.Nil(t, denied)
			return rollbackCoverage
		})
		require.ErrorIs(t, e, rollbackCoverage)
		n, e := rel.Observability.DrainFrozenCapacityPage(ctx, key, 100)
		require.NoError(t, e)
		require.Equal(t, 1, n)
		read(rel, 145, 5)
		// An unknown/mismatching origin is not an ancestral derivative. Roll back
		// each deliberate corrupt fixture without changing the real switch test.
		for _, mutation := range []string{
			"DELETE FROM of_node_capacity_hours WHERE node_id=? AND baseline",
			"UPDATE of_node_capacity_hours SET network_rx_bytes=network_rx_bytes+1 WHERE node_id=? AND baseline",
			"UPDATE of_node_capacity_samples SET published_revision=1 WHERE node_id=?",
		} {
			rollback := errors.New("rollback fixture")
			e = db.WithinTx(ctx, func(tx context.Context) error {
				require.NoError(t, db.DB(tx).Exec(mutation, node).Error)
				bad, e := logstore.BuildForMigration(tx, dialect)
				require.NoError(t, e)
				denied, e := logstore.PrepareFrozenCapacityTransfer(tx, bad, ch, now)
				require.Error(t, e)
				require.Nil(t, denied)
				return rollback
			})
			require.ErrorIs(t, e, rollback)
			read(ch, 105, 4)
		}
		prepared := plan(rel, ch)
		require.NoError(t, prepared.Close())
		require.NoError(t, ch.Observability.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{row}))
		retry := plan(rel, ch)
		require.NoError(t, retry.ApplyAndVerify(ctx))
		require.NoError(t, retry.ApplyAndVerify(ctx))
		require.NoError(t, retry.Close())
		read(rel, 145, 5)
		read(ch, 145, 5)
		// Shared original alone is insufficient if both sides now have their own
		// new observation. Preserve each side's actual, independently verified fact.
		left, right := row, row
		left.ID++
		left.CapturedAt = left.CapturedAt.Add(time.Minute)
		left.NetworkRxBytes = 160
		right.ID += 2
		right.CapturedAt = right.CapturedAt.Add(2 * time.Minute)
		right.NetworkRxBytes = 155
		for _, r := range []struct {
			s *logstore.Store
			v m.NodeMetricSnapshot
		}{{rel, left}, {ch, right}} {
			require.NoError(t, r.s.Observability.BatchInsertNodeMetricSnapshots(ctx, []m.NodeMetricSnapshot{r.v}))
			n, e = r.s.Observability.DrainFrozenCapacityPage(ctx, key, 101)
			require.NoError(t, e)
			require.Equal(t, 1, n)
		}
		refused, e := logstore.PrepareFrozenCapacityTransfer(ctx, rel, ch, now)
		require.ErrorContains(t, e, "divergent")
		require.Nil(t, refused)
		read(rel, 155, 6)
		read(ch, 150, 6)
	})
}
