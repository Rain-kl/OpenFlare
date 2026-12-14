// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tasks

import (
	"context"
	"fmt"
	"testing"
	"time"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntelligenceAnalysisHandlerLifecycle(t *testing.T) {
	RegisterTasks()
	meta := task.GetTaskMeta(TaskTypeIntelligenceAnalysis)
	require.NotNil(t, meta)
	require.Equal(t, IntelligenceAnalysisTask, meta.AsynqTask)
	require.Equal(t, task.QueueDefault, meta.Queue)

	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
		st, err := logstore.Active(ctx)
		require.NoError(t, err)

		base := time.Now().UTC().Truncate(time.Second).Add(-30 * time.Minute)
		require.NoError(t, st.AccessLogs.EnsurePartitions(ctx, base, time.Now()))
		var logs []m.NodeAccessLog
		for i := range 3 {
			at := base.Add(time.Duration(i) * time.Second)
			ip := fmt.Sprintf("192.0.2.%d", 40+i)
			logs = append(logs, m.NodeAccessLog{
				ID: uint64(i + 1), NodeID: "edge", Host: "task.example",
				LoggedAt: at, StartedAtUnixUs: at.UnixMicro(),
				RemoteAddr: ip, PeerAddr: ip, ClientIPSource: "peer",
				StatusCode: 404, Path: "/probe",
			})
		}
		require.NoError(t, st.AccessLogs.BatchInsertNodeAccessLogs(ctx, logs))

		h := &IntelligenceAnalysisHandler{}

		// 1. Paused state skips cleanly without acquiring lease.
		paused, err := cpsecurity.PauseAnalysis(ctx)
		require.NoError(t, err)
		require.True(t, paused)
		res, err := h.execute(ctx, time.Minute, 0)
		require.NoError(t, err)
		require.Contains(t, res.Message, "paused")

		// 2. Active lease contention skips cleanly.
		resumed, err := cpsecurity.ResumeAnalysis(ctx)
		require.NoError(t, err)
		require.True(t, resumed)
		ok, err := cpsecurity.AcquireAnalysisLease(ctx, "existing-holder", time.Minute)
		require.NoError(t, err)
		require.True(t, ok)
		res, err = h.execute(ctx, time.Minute, 0)
		require.NoError(t, err)
		require.Contains(t, res.Message, "active lease")
		require.NoError(t, cpsecurity.ReleaseAnalysisLease(ctx, "existing-holder", nil))

		// 3. Parent context cancellation (shutdown) returns cleanly and does not set failed flag.
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		res, err = h.execute(canceledCtx, time.Minute, 0)
		require.NoError(t, err)
		require.Contains(t, res.Message, "shutdown")
		progressAfterCancel, err := cpsecurity.ReadProgress(ctx)
		require.NoError(t, err)
		require.False(t, progressAfterCancel.Failed)

		// 4. Disabled engine skips cleanly.
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyIntelligenceEngineEnabled, "false"))
		res, err = h.execute(ctx, time.Minute, 0)
		require.NoError(t, err)
		require.Contains(t, res.Message, "disabled")
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyIntelligenceEngineEnabled, "true"))

		// 5. Normal execution completes sweep, clears lease and last_error.
		res, err = h.execute(ctx, time.Minute, 0)
		require.NoError(t, err)
		require.Contains(t, res.Message, "completed")
		pDone, err := cpsecurity.ReadProgress(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 3, pDone.Processed)
		require.False(t, pDone.Processing)
		require.False(t, pDone.Active)
		require.False(t, pDone.Failed)

		// 6. Failure on logstore query records Failed state and releases lease.
		require.NoError(t, conn.Exec("DROP TABLE of_node_access_logs").Error)
		_, err = h.execute(ctx, time.Minute, 0)
		require.Error(t, err)
		pErr, err := cpsecurity.ReadProgress(ctx)
		require.NoError(t, err)
		require.True(t, pErr.Failed)
		require.False(t, pErr.Active)

		var lastError string
		require.NoError(t, conn.Raw("SELECT last_error FROM of_intelligence_progress WHERE id = 1").Scan(&lastError).Error)
		require.NotEmpty(t, lastError)
	})
}
