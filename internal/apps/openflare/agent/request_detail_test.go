// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const scopedRequestID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func detailInput(t *testing.T, now time.Time, checksum string) protocol.NodePayload {
	t.Helper()
	const batch = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const wire = `{
        "access_log_batches":[{"batch_id":"%s","issued_at":%d,"logs":[
            {"request_id":"%s","logged_at_unix":%d,"host":"example.test","path":"/example","detail_state":"collected",
             "waf":{"action":"observed"},"site_match":{"route_id":2,"release_sequence":9,"payload_checksum":"%s"}}
        ]}],
        "access_log_details":[{"batch_id":"%s","request_id":"%s","query":"token=RAW_QUERY","headers":[{"name":"cookie","value":"sid=RAW_COOKIE"}],"body_state":"projected","body":"raw-body-payload"}]
    }`
	p := protocol.NodePayload{
		SchemaVersion: protocol.EdgeSchemaVersion, AccessLogBatches: []protocol.AccessLogBatch{},
		Engine: enginePingora, ContractVersion: edgeconfig.ContractVersion, ConfigSyncVersion: protocol.EdgeConfigSyncVersion, IP: "192.0.2.100", Version: "0.1.0",
	}
	require.NoError(t, json.Unmarshal([]byte(fmt.Sprintf(wire, batch, now.Unix(), scopedRequestID, now.Add(-time.Minute).Unix(), checksum, batch, scopedRequestID)), &p))
	return p
}

func TestRequestDetailFixedDeadline(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	input := detailInput(t, now, strings.Repeat("c", 64))
	b := &input.AccessLogBatches[0]
	policy := detailPolicy{scope: "security_v1", retention: time.Hour, reportedAt: now}
	for _, tc := range []struct{ logged, issued, want time.Duration }{
		{-time.Hour, 0, 0}, {time.Minute, 0, time.Hour}, {-time.Minute, 0, 59 * time.Minute}, {0, -time.Minute, 59 * time.Minute}, {time.Minute, time.Minute, time.Hour},
	} {
		b.IssuedAt = now.Add(tc.issued).Unix()
		row := &model.OpenFlareAccessLog{LoggedAt: now.Add(tc.logged), SiteRouteID: 2, SiteReleaseSequence: 9, SitePayloadChecksum: strings.Repeat("c", 64), DetailState: "collected", RequestID: scopedRequestID}
		policy.attach(input.AccessLogDetails, b, []*model.OpenFlareAccessLog{row})
		if tc.want == 0 {
			require.Nil(t, row.PendingDetail)
			continue
		}
		require.NotNil(t, row.PendingDetail)
		require.Equal(t, now.Add(tc.want).UnixMicro(), row.PendingDetail.ExpiresAtUnixUs)
	}
}

func TestRequestDetailHeartbeat(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		ctx := t.Context()
		for k, v := range map[string]string{model.ConfigKeyLogDatabase: dialect, model.ConfigKeyLogDBMigration: "", model.ConfigKeyGeoIPProvider: "disabled"} {
			require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, k, v))
		}
		const snapshot = `{"routes":[{"id":2,"domains":["example.test"],"enabled":true}]}`
		encoded, err := edgeconfig.Encode(snapshot, "[]")
		require.NoError(t, err)
		digest := resourceDigest(encoded)
		release := fixtures.ConfigVersion{Version: "detail-" + dialect, Engine: enginePingora, IsActive: true, ReleaseSequence: 9, PayloadChecksum: digest, Checksum: digest, SnapshotJSON: snapshot, SupportFilesJSON: "[]", CreatedBy: "test"}
		require.NoError(t, conn.Create(&release).Error)
		node := &cpnode.OpenFlareNode{NodeID: "detail-edge", GeoManualOverride: true, Name: "edge", NodeType: nodeTypeEdge, Engine: enginePingora, AccessToken: "test-detail-token"}
		require.NoError(t, cpnode.CreateNode(ctx, node))
		now := time.Now().UTC().Truncate(time.Second)
		data := detailInput(t, now, digest)
		var d logstore.AccessDelivery
		var rows []m.NodeAccessLog
		logstore.SetAccessLogHooks(logstore.AccessLogHooks{QueueAccessDelivery: func(_ context.Context, delivery logstore.AccessDelivery, r []m.NodeAccessLog) error {
			d, rows = delivery, r
			return nil
		}})
		t.Cleanup(func() { logstore.SetAccessLogHooks(logstore.AccessLogHooks{}) })
		beat := func(p protocol.NodePayload, grant string) []string {
			t.Helper()
			rows = nil
			result, err := HeartbeatNode(ctx, node, p)
			require.NoError(t, err)
			require.Equal(t, grant, result.AccessDetailScope)
			return result.AccessLogReceipts
		}
		require.Empty(t, beat(data, ""))
		require.Len(t, rows, 1)
		require.Nil(t, rows[0].PendingDetail)
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyRequestDetailCaptureEnabled, "true"))
		idle := data
		idle.AccessLogBatches = nil
		_, err = HeartbeatNode(ctx, node, idle)
		require.ErrorContains(t, err, errAccessBatchInvalid)
		idle.AccessLogBatches = []protocol.AccessLogBatch{}
		idle.AccessLogDetails = nil
		require.Empty(t, beat(idle, "security_v1"))
		require.Empty(t, beat(detailInput(t, now, strings.Repeat("e", 64)), "security_v1"))
		require.Len(t, rows, 1)
		require.Nil(t, rows[0].PendingDetail)
		require.Empty(t, beat(data, "security_v1"))
		require.Len(t, rows, 1)
		require.NotNil(t, rows[0].PendingDetail)
		deadline := now.Add(72*time.Hour - time.Minute).UnixMicro()
		require.Equal(t, deadline, rows[0].PendingDetail.ExpiresAtUnixUs)
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyRequestDetailRetentionDays, "1"))
		st, err := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, err)
		require.NoError(t, st.AccessLogs.EnsurePartitions(ctx, now.Add(-time.Minute), now))
		require.NoError(t, logstore.CommitAccessDelivery(ctx, d, rows))
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyRequestDetailCaptureEnabled, "false"))
		require.Equal(t, []string{d.BatchID}, beat(data, ""))
		require.Nil(t, rows)
		hits, err := st.AccessLogs.List(ctx, model.OpenFlareAccessLogQuery{NodeID: node.NodeID, RequestID: scopedRequestID})
		require.NoError(t, err)
		require.Len(t, hits, 1)
		projection, err := st.AccessLogs.OpenRequestDetail(ctx, hits[0])
		require.NoError(t, err)
		require.Equal(t, deadline, projection.ExpiresAtUnixUs)
		require.Equal(t, "token=RAW_QUERY", projection.Query)
		require.Len(t, projection.Headers, 1)
		require.Equal(t, "cookie", projection.Headers[0].Name)
		require.NotNil(t, projection.Headers[0].Value)
		require.Equal(t, "sid=RAW_COOKIE", *projection.Headers[0].Value)
		require.Equal(t, "projected", projection.BodyState)
		require.NotNil(t, projection.Body)
		require.Equal(t, "raw-body-payload", *projection.Body)
	})
}
