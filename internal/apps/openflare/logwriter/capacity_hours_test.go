// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logwriter

import (
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Drive the real production sweep without sleeping in CI. Compare durations
// requested by the worker, not latency of other processes on a shared runner.
func TestCapacityWorkerHotAndLateInputs(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, _ *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
		st, err := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, err)
		h := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
		const hot = "a-hot-test"
		const cold = "z-cold-test"
		key := func(n string) m.CapacityHourKey { return m.CapacityHourKey{NodeID: n, Hour: h.Unix()} }
		const count = 4097
		for i := 0; i < count; i += 100 {
			rows := make([]m.NodeMetricSnapshot, min(100, count-i))
			for j := range rows {
				k := i + j
				rows[j] = m.NodeMetricSnapshot{NodeID: hot, ID: uint64(1900000 + k), CapturedAt: h.Add(time.Duration(k+1) * time.Millisecond)}
			}
			require.NoError(t, st.Observability.BatchInsertNodeMetricSnapshots(ctx, rows))
		}
		var sweep capacitySweep
		step := func(wait time.Duration) {
			t.Helper()
			got, e := sweep.step(ctx)
			require.NoError(t, e)
			require.Equal(t, wait, got)
		}
		fact := func(n string, want int) {
			t.Helper()
			prior := key(n)
			prior.Hour--
			rows, e := st.Observability.ListCapacityFacts(ctx, h.Unix(), &prior, 1)
			require.NoError(t, e)
			require.Len(t, rows, 1)
			require.Equal(t, key(n), rows[0].Key())
			require.EqualValues(t, want, rows[0].CPUUsageCount)
		}
		step(capacityBusyPoll)
		require.Equal(t, hot, sweep.cursor.NodeID)
		fact(hot, count)
		// A later insert with an earlier timestamp must not be falsely covered;
		// the cold node arriving mid-sweep must publish before the hot key repeats.
		newRows := []m.NodeMetricSnapshot{{NodeID: hot, ID: 2000000, CapturedAt: h}, {NodeID: cold, ID: 2100000, CapturedAt: h}}
		require.NoError(t, st.Observability.BatchInsertNodeMetricSnapshots(ctx, newRows))
		step(capacityBusyPoll)
		require.Equal(t, cold, sweep.cursor.NodeID)
		fact(cold, 1)
		fact(hot, count)
		step(capacityBusyPoll)
		require.Nil(t, sweep.cursor)
		step(capacityBusyPoll)
		require.Equal(t, hot, sweep.cursor.NodeID)
		fact(hot, count+1)
		step(capacityIdlePoll)
		step(capacityIdlePoll)
	})
}
