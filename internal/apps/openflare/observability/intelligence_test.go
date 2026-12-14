// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntelligenceReplayAndControls(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
		st, err := logstore.Active(ctx)
		require.NoError(t, err)
		user := identity.User{ID: idgen.NextUint64ID(), Username: "replay-admin", Nickname: "replay", Email: "replay@example.test", IsActive: true, IsAdmin: true}
		require.NoError(t, identity.CreateUser(ctx, &user))

		detectorUp, workerUp := true, true
		router := testhelper.NewTestGinEngine(func(c *gin.Context) { oauth.SetToContext(c, oauth.UserObjKey, &user) })
		router.GET("/intelligence", IntelligenceHandler(
			func() bool { return detectorUp },
			func(context.Context) bool { return workerUp },
		))
		router.POST("/replay", ReplayIntelligenceHandler)
		router.POST("/pause", PauseIntelligenceHandler)
		router.POST("/start", StartIntelligenceHandler)

		call := func(method, path string, want int) []byte {
			t.Helper()
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
			require.Equal(t, want, rec.Code, rec.Body.String())
			return rec.Body.Bytes()
		}

		base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
		require.NoError(t, st.AccessLogs.EnsurePartitions(ctx, base, time.Now()))
		ip := netip.MustParseAddr("192.0.2.11")
		var rows []m.NodeAccessLog
		for i := 1; i <= 539; i++ {
			r := m.NodeAccessLog{ID: uint64(i), NodeID: "edge", Host: "192.0.2.2", RemoteAddr: ip.String(), LoggedAt: base.Add(time.Duration(i) * 100 * time.Millisecond), Path: fmt.Sprintf("/test/%d", i%11), StatusCode: 421}
			rows = append(rows, r)
			r.ID += 1000
			r.RequestID = fmt.Sprintf("%032x", i)
			r.StartedAtUnixUs = r.LoggedAt.UnixMicro()
			r.RemoteAddr = ip.Next().String()
			r.PeerAddr = r.RemoteAddr
			r.ClientIPSource = "peer"
			rows = append(rows, r)
		}
		for len(rows) > 0 {
			n := min(50, len(rows))
			require.NoError(t, st.AccessLogs.BatchInsertNodeAccessLogs(ctx, rows[:n]))
			rows = rows[n:]
		}
		advance := func(more bool) {
			t.Helper()
			ok, _, e := security.AnalyzeNextPage(ctx)
			require.NoError(t, e)
			require.Equal(t, more, ok)
		}
		advance(true)
		advance(false)
		read := func(at time.Time) time.Time {
			t.Helper()
			reviews, e := (reviewReader{}).Assessments(ctx, []netip.Addr{ip, ip.Next()}, at)
			require.NoError(t, e)
			require.Len(t, reviews, 2)
			require.Equal(t, "insufficient", reviews[ip].Status)
			require.Nil(t, reviews[ip].Score)
			require.Zero(t, reviews[ip].Eligible)
			require.Equal(t, "scored", reviews[ip.Next()].Status)
			require.Equal(t, 539, reviews[ip.Next()].Observed)
			require.Equal(t, 539, reviews[ip.Next()].Eligible)
			require.Equal(t, security.ThreatModelVersion, reviews[ip.Next()].ModelVersion)
			require.GreaterOrEqual(t, *reviews[ip.Next()].Score, 75)
			require.Equal(t, 1, *reviews[ip.Next()].Episodes)
			require.Len(t, reviews[ip.Next()].Signals, 1)
			require.Equal(t, security.CategoryReconProbing, reviews[ip.Next()].Signals[0].Category)
			return *reviews[ip.Next()].AssessedAt
		}
		before := time.Now()
		first := read(before)

		// Engine disabled blocks replay, pause, and start with 409.
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyIntelligenceEngineEnabled, "false"))
		call(http.MethodPost, "/replay", http.StatusConflict)
		call(http.MethodPost, "/pause", http.StatusConflict)
		call(http.MethodPost, "/start", http.StatusConflict)
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyIntelligenceEngineEnabled, "true"))

		// Trigger replay, verify queued, advance sweep, verify duplicate conflict, then finish.
		call(http.MethodPost, "/replay", http.StatusOK)
		call(http.MethodPost, "/replay", http.StatusConflict)
		progress, err := security.ReadProgress(ctx)
		require.NoError(t, err)
		require.True(t, progress.Replaying)
		require.Equal(t, first, read(time.Now()))
		advance(true)
		call(http.MethodPost, "/replay", http.StatusConflict)

		// Total-average rate & ETA consistency while actively processing.
		require.NoError(t, conn.Exec(`UPDATE of_intelligence_progress SET processed=10, total=50, elapsed_us=2000000 WHERE id=1`).Error)
		var resp struct {
			Data intelligenceStatus `json:"data"`
		}
		require.NoError(t, json.Unmarshal(call(http.MethodGet, "/intelligence", http.StatusOK), &resp))
		require.True(t, resp.Data.Processing)
		require.False(t, resp.Data.Paused)
		require.True(t, resp.Data.ScorerRunning)
		require.InDelta(t, 5.0, resp.Data.Rate, 1e-6)
		require.NotNil(t, resp.Data.ETASeconds)
		require.EqualValues(t, int64(math.Ceil(40.0/5.0)), *resp.Data.ETASeconds)

		// Pause zeroes rate/eta_seconds, exposes paused=true, and still permits full replay.
		call(http.MethodPost, "/pause", http.StatusOK)
		require.NoError(t, json.Unmarshal(call(http.MethodGet, "/intelligence", http.StatusOK), &resp))
		require.True(t, resp.Data.Paused)
		require.False(t, resp.Data.Processing)
		require.Zero(t, resp.Data.Rate)
		require.Nil(t, resp.Data.ETASeconds)

		// Resume via start clears paused and preserves breakpoint until replay finishes.
		call(http.MethodPost, "/start", http.StatusOK)
		require.NoError(t, json.Unmarshal(call(http.MethodGet, "/intelligence", http.StatusOK), &resp))
		require.False(t, resp.Data.Paused)

		// Reset checkpoint processed=0 and total=2 to match inserted rows before finishing sweep cleanly.
		require.NoError(t, conn.Exec(`UPDATE of_intelligence_progress SET processed=0, total=2 WHERE id=1`).Error)
		advance(false)
		progress, err = security.ReadProgress(ctx)
		require.NoError(t, err)
		require.False(t, progress.Replaying)
		require.NotNil(t, progress.ReplayAt)
		require.EqualValues(t, 2, progress.Processed)
		require.True(t, read(time.Now()).After(first))
		require.Equal(t, first, read(before))
	})
}
