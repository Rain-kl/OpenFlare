// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/observability"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	pkggeoip "github.com/Rain-kl/OpenFlare/pkg/geoip"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAccessBatchValidation(t *testing.T) {
	logs := []protocol.NodeAccessLog{{Path: "/example"}}
	batch := protocol.AccessLogBatch{BatchID: strings.Repeat("a", 32), IssuedAt: 1, Logs: logs}
	require.False(t, validAccessBatches(nil))
	require.True(t, validAccessBatches([]protocol.AccessLogBatch{}))
	require.True(t, validAccessBatches([]protocol.AccessLogBatch{batch}))
	require.False(t, validAccessBatches([]protocol.AccessLogBatch{batch, batch}))
	batch.Logs = make([]protocol.NodeAccessLog, logstore.MaxAccessBatchItems+1)
	require.False(t, validAccessBatches([]protocol.AccessLogBatch{batch}))
}

func TestAccessDetailStateIsOptionalMetadata(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	const prefix = `{"request_id":"` + id + `",`
	const observed = `"waf":{"action":"observed"},`
	for _, c := range []struct{ input, want string }{
		{prefix + `"detail_state":"disabled"}`, "disabled"},
		{prefix + `"detail_state":"not_observed"}`, "not_observed"},
		{prefix + `"detail_state":"over_limit"}`, "over_limit"},
		{prefix + observed + `"detail_state":"collected"}`, "collected"},
		{prefix + `"detail_state":"collected"}`, ""},
		{prefix + `"detail_state":"newer"}`, ""},
		{prefix + `"detail_state":{"noise":"ignore"}}`, ""},
		{`{"detail_state":"disabled"}`, ""},
		{`{}`, ""},
	} {
		var item protocol.NodeAccessLog
		require.NoError(t, json.Unmarshal([]byte(c.input), &item))
		for _, readback := range []bool{false, true} {
			rows, err := buildAccessRecords(t.Context(), "node", []protocol.NodeAccessLog{item}, time.Now(), nil, false, readback)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, c.want, rows[0].DetailState)
		}
	}
	// Empty markers must not change pre-upgrade ClickHouse reservation hashes.
	b, err := json.Marshal(m.NodeAccessLog{})
	require.NoError(t, err)
	require.NotContains(t, string(b), "DetailState")
}

func TestAccessFailureProjection(t *testing.T) {
	var logs []protocol.NodeAccessLog
	require.NoError(t, json.Unmarshal([]byte(`[
        {"status_code":502,"failure":{"reason":"origin_dns","origin":"c1:10881","attempts":2}},
        {"status_code":503,"failure":{"reason":"origin_response","origin":"[::1]:8080","attempts":1}},
        {"status_code":500,"failure":{"reason":"waf_failed","origin":"user:secret@example.org:80/path?token=unsafe"}},
        {"status_code":502,"failure":{"reason":"raw secret"}},
        {"status_code":200,"failure":{"reason":"origin_dns","origin":"c1:80"}},
        {"status_code":502},
        {"status_code":200,"cache_status":"-","cache_reason":"set_cookie","origin_fetched":true,"origin_bytes":87},
        {"status_code":200,"cache_status":"-","cache_reason":"arbitrary private data"},
        {"status_code":200,"cache_status":"HIT","cache_reason":"private"},
        {"status_code":200,"cache_status":"-","cache_reason":"shared_cache_not_declared"},
        {"status_code":200,"cache_status":"-","cache_reason":"cache_excluded"},
        {"status_code":200,"cache_status":"-","cache_reason":"content_type_mismatch"},
        {"status_code":200,"cache_status":"-","cache_reason":"vary_unsupported"},
        {"status_code":200,"cache_status":"-","cache_reason":"unrecognized_request_header"}
    ]`), &logs))
	for _, readback := range []bool{false, true} {
		rows, err := buildAccessRecords(t.Context(), "node", logs, time.Now(), nil, false, readback)
		require.NoError(t, err)
		require.Len(t, rows, len(logs))
		require.Equal(t, "origin_dns", rows[0].ErrorReason)
		require.Equal(t, "c1:10881", rows[0].ErrorOrigin)
		require.EqualValues(t, 2, rows[0].OriginAttempts)
		require.Equal(t, "[::1]:8080", rows[1].ErrorOrigin)
		require.Equal(t, "waf_failed", rows[2].ErrorReason)
		require.Empty(t, rows[2].ErrorOrigin)
		require.Equal(t, "set_cookie", rows[6].CacheReason)
		require.True(t, rows[6].OriginFetched)
		require.EqualValues(t, 87, rows[6].OriginBytes)
		require.Empty(t, rows[7].CacheReason)
		require.Empty(t, rows[8].CacheReason)
		require.Equal(t, "shared_cache_not_declared", rows[9].CacheReason)
		require.Equal(t, "cache_excluded", rows[10].CacheReason)
		require.Equal(t, "content_type_mismatch", rows[11].CacheReason)
		require.Equal(t, "vary_unsupported", rows[12].CacheReason)
		require.Equal(t, "unrecognized_request_header", rows[13].CacheReason)
		for _, row := range rows[3:] {
			require.Empty(t, row.ErrorReason)
			require.Empty(t, row.ErrorOrigin)
		}
	}
}

func TestAccessMethodMetadata(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	for _, tc := range []struct{ raw, want string }{
		{`"GET"`, "GET"}, {`"OPTIONS"`, "OPTIONS"}, {`"PATCH"`, "PATCH"}, {`"REPORT"`, "OTHER"}, {`"get"`, "OTHER"}, {`"OTHER"`, "OTHER"}, {"null", ""}, {"123", ""},
	} {
		var log protocol.NodeAccessLog
		require.NoError(t, json.Unmarshal([]byte(`{"request_id":"`+id+`","http_method":`+tc.raw+"}"), &log))
		for _, readback := range []bool{false, true} {
			rows, err := buildAccessRecords(t.Context(), "edge", []protocol.NodeAccessLog{log}, time.Now(), nil, false, readback)
			require.NoError(t, err)
			require.Equal(t, tc.want, rows[0].HTTPMethod)
		}
	}
	b, err := json.Marshal(m.NodeAccessLog{})
	require.NoError(t, err)
	require.NotContains(t, string(b), "HTTPMethod")
}

func TestAccessBatchHeartbeat(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDatabase, dialect))
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyLogDBMigration, ""))
		// No external geolocation provider belongs in a delivery test.
		require.NoError(t, settings.SaveOrUpdateSystemConfig(ctx, model.ConfigKeyGeoIPProvider, "disabled"))
		node := &cpnode.OpenFlareNode{NodeID: "receipt-edge", GeoManualOverride: true, Name: "edge", NodeType: nodeTypeEdge, Engine: enginePingora, AccessToken: "test-edge-token"}
		require.NoError(t, cpnode.CreateNode(ctx, node))
		const first = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		const second = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		now := time.Now().UTC()
		payload := protocol.NodePayload{SchemaVersion: protocol.EdgeSchemaVersion, Engine: enginePingora, ContractVersion: edgeconfig.ContractVersion, ConfigSyncVersion: protocol.EdgeConfigSyncVersion, IP: "192.0.2.100", Version: "0.1.0"}
		decode := func(path string) {
			raw := fmt.Sprintf(`[{"batch_id":"%s","issued_at":%d,"digest":"client-claim","logs":[{"request_id":"12345678901234567890123456789012","detail_state":"collected","path":"%s?private=sample","host":"site.example","logged_at_unix":%d,"waf":{"action":"observed","request":{"message":"SYNTHETIC-DETAIL"}}}]},{"batch_id":"%s","issued_at":%d,"logs":[{"path":"/second"}]}]`, first, now.Unix(), path, now.Unix(), second, now.Unix())
			require.NoError(t, json.Unmarshal([]byte(raw), &payload.AccessLogBatches))
		}
		// An idle Edge must send []; an omitted array must not withdraw a capability.
		payload.AccessLogBatches = []protocol.AccessLogBatch{}
		payload.HealthEvents = []protocol.NodeHealthEvent{{EventType: "sync_error", Severity: "warning"}}
		_, err := HeartbeatNode(ctx, node, payload)
		require.NoError(t, err)
		events, err := observability.ListActiveHealthEvents(ctx)
		require.NoError(t, err)
		require.Len(t, events, 1)
		// Retransmissions preserve an attempt, a new attempt closes its predecessor.
		rollback := protocol.NodeHealthEvent{
			EventType: "update_rolled_back", Severity: "warning", TriggeredAtUnix: now.Unix(),
			Metadata: map[string]string{"attempt_id": "first"},
		}
		payload.HealthEvents = append(payload.HealthEvents, rollback)
		const blockEvent = "test:reject_health_event"
		writes := conn.Callback().Create()
		require.NoError(t, writes.Before("gorm:create").Register(blockEvent, func(tx *gorm.DB) {
			if tx.Statement.Table == "of_node_health_events" {
				tx.AddError(context.DeadlineExceeded)
			}
		}))
		reply, err := HeartbeatNode(ctx, node, payload)
		require.NoError(t, writes.Remove(blockEvent))
		require.NoError(t, err)
		require.True(t, reply.RetryHealthEvents)
		for _, attempt := range []string{"first", "first", "second"} {
			rollback.Metadata["attempt_id"] = attempt
			reply, err = HeartbeatNode(ctx, node, payload)
			require.NoError(t, err)
			require.False(t, reply.RetryHealthEvents)
		}
		history, err := observability.ListHealthEvents(ctx, node.NodeID, false, 10)
		require.NoError(t, err)
		require.Len(t, history, 3)
		for _, event := range history {
			if event.EventType == "sync_error" {
				require.Equal(t, "active", event.Status)
			} else if event.Status == "resolved" {
				require.JSONEq(t, `{"attempt_id":"first"}`, event.MetadataJSON)
			} else {
				require.JSONEq(t, `{"attempt_id":"second"}`, event.MetadataJSON)
			}
		}
		// An early wake can resolve an alert without another host sample.
		payload.HealthEvents = []protocol.NodeHealthEvent{}
		_, err = HeartbeatNode(ctx, node, payload)
		require.NoError(t, err)
		events, err = observability.ListActiveHealthEvents(ctx)
		require.NoError(t, err)
		require.Empty(t, events)
		// A lost response and restart must not reopen an already resolved event.
		payload.HealthEvents = []protocol.NodeHealthEvent{rollback}
		_, err = HeartbeatNode(ctx, node, payload)
		require.NoError(t, err)
		history, err = observability.ListHealthEvents(ctx, node.NodeID, false, 10)
		require.NoError(t, err)
		require.Len(t, history, 3)
		for _, event := range history {
			require.Equal(t, "resolved", event.Status)
		}
		payload.HealthEvents = []protocol.NodeHealthEvent{}
		payload.AccessLogBatches = nil
		_, err = HeartbeatNode(ctx, node, payload)
		require.ErrorContains(t, err, errAccessBatchInvalid)
		stored, err := cpnode.GetNodeByNodeID(ctx, node.NodeID)
		require.NoError(t, err)
		require.True(t, stored.HasCapability(accessReceiptCapability))
		decode("/first")
		var delivery logstore.AccessDelivery
		var rows []m.NodeAccessLog
		logstore.SetAccessLogHooks(logstore.AccessLogHooks{QueueAccessDelivery: func(_ context.Context, d logstore.AccessDelivery, batch []m.NodeAccessLog) error {
			if d.BatchID == second {
				return logstore.ErrDeliveryUnavailable
			}
			delivery, rows = d, batch
			return nil
		}})
		t.Cleanup(func() { logstore.SetAccessLogHooks(logstore.AccessLogHooks{}) })
		// A blocked primary receipt lookup shares one budget across siblings.
		const callback = "test:slow_access_receipt"
		var delayed int
		q := conn.Callback().Query()
		require.NoError(t, q.Before("gorm:query").Register(callback, func(tx *gorm.DB) {
			if tx.Statement.Table != "w_access_delivery_receipts" {
				return
			}
			delayed++
			select {
			case <-tx.Statement.Context.Done():
				_ = tx.AddError(tx.Statement.Context.Err())
			case <-time.After(2 * time.Second):
				_ = tx.AddError(context.DeadlineExceeded)
			}
		}))
		started := time.Now()
		result, err := HeartbeatNode(ctx, node, payload)
		elapsed := time.Since(started)
		require.NoError(t, q.Remove(callback))
		require.NoError(t, err)
		require.Equal(t, 1, delayed)
		require.Less(t, elapsed, time.Second)
		require.Empty(t, result.AccessLogReceipts)
		require.Nil(t, rows)
		t.Logf("two groups, blocked receipt lookup: %s; no release", elapsed)
		// Same payload is eligible on the very next healthy heartbeat.
		result, err = HeartbeatNode(ctx, node, payload)
		require.NoError(t, err)
		require.Empty(t, result.AccessLogReceipts)
		require.Equal(t, node.NodeID, delivery.NodeID)
		require.NotEqual(t, "client-claim", delivery.Digest)
		require.Len(t, rows, 1)
		require.Equal(t, node.NodeID, rows[0].NodeID)
		require.Equal(t, "/first", rows[0].Path)
		require.Equal(t, "collected", rows[0].DetailState)
		require.Equal(t, "observed", rows[0].WAFAction)
		require.NotContains(t, rows[0].WAFAudit, "SYNTHETIC-DETAIL")
		require.NotContains(t, rows[0].WAFAudit, `"request"`)
		require.Equal(t, "SYNTHETIC-DETAIL", payload.AccessLogBatches[0].Logs[0].WAF.Request.Message)
		store, err := logstore.BuildForMigration(ctx, dialect)
		require.NoError(t, err)
		require.NoError(t, store.AccessLogs.EnsurePartitions(ctx, now, now))
		require.NoError(t, logstore.CommitAccessDelivery(ctx, delivery, rows))
		result, err = HeartbeatNode(ctx, node, payload)
		require.NoError(t, err)
		require.Equal(t, []string{first}, result.AccessLogReceipts)
		decode("/changed")
		result, err = HeartbeatNode(ctx, node, payload)
		require.NoError(t, err)
		require.Empty(t, result.AccessLogReceipts)
	})
}

func projectTestLogs(ctx context.Context, node *cpnode.OpenFlareNode, logs []protocol.NodeAccessLog, reportedAt time.Time) ([]*model.OpenFlareAccessLog, error) {
	return buildAccessRecords(ctx, node.NodeID, logs, reportedAt, requestSiteScope(ctx, node), false, false)
}

func TestBuildNodeAccessLogRecordsUTCMicroseconds(t *testing.T) {
	reported := time.Date(2026, 7, 12, 8, 1, 0, 123456789, time.FixedZone("local", 8*60*60))
	const wire = `{"logs":[{"logged_at_unix":1783814399,"logged_at_unix_us":1783814399999999,"started_at_unix_us":1783814399000001},{"logged_at_unix":1783814400},{"logged_at_unix":1783814400,"logged_at_unix_us":1783814399999999},{"logged_at_unix_us":1783814400000001},{"logged_at_unix_us":9223372036854775807},{"logged_at_unix":9223372036854775807}]}`
	var payload protocol.AccessLogBatch
	require.NoError(t, json.Unmarshal([]byte(wire), &payload))
	require.Equal(t, int64(1783814399000001), payload.Logs[0].StartedAtUnixUs)
	records, err := projectTestLogs(context.Background(), &cpnode.OpenFlareNode{NodeID: "edge-a"}, payload.Logs, reported)
	require.NoError(t, err)
	midnight := time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC)
	fallback := reported.UTC().Truncate(time.Microsecond)
	expected := []time.Time{midnight.Add(-time.Microsecond), midnight, midnight, midnight.Add(time.Microsecond), fallback, fallback}
	require.Len(t, records, len(expected))
	for i, want := range expected {
		require.Equal(t, want, records[i].LoggedAt, "record %d", i)
	}
}

func TestBuildNodeAccessLogRecordsKeepsOnlySupportedRequestContext(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	const id = "0123456789abcdef0123456789abcdef"
	base := protocol.NodeAccessLog{
		RequestID: id, StartedAtUnixUs: now.UnixMicro() - 1, LoggedAtUnixUs: now.UnixMicro(),
		RemoteAddr: "192.0.2.1", PeerAddr: "::ffff:192.0.2.1",
	}
	forwarded := base
	forwarded.PeerAddr = "2001:db8::7"
	forwarded.ForwardedClientIP = true
	invalid := base
	invalid.StartedAtUnixUs = now.UnixMicro() + 1
	invalid.PeerAddr = "192.0.2.2"
	invalid.RequestID = strings.ToUpper(id)
	legacy := protocol.NodeAccessLog{RemoteAddr: "192.0.2.1", RequestTimeMs: 80}
	zero := protocol.NodeAccessLog{RequestID: strings.Repeat("0", 32)}
	records, err := projectTestLogs(t.Context(), &cpnode.OpenFlareNode{NodeID: "edge"}, []protocol.NodeAccessLog{base, invalid, legacy, zero, forwarded}, now)
	require.NoError(t, err)
	require.Len(t, records, 5)
	require.Equal(t, id, records[0].RequestID)
	require.Equal(t, base.StartedAtUnixUs, records[0].StartedAtUnixUs)
	require.Equal(t, "peer", records[0].ClientIPSource)
	require.Equal(t, "192.0.2.1", records[0].PeerAddr)
	for _, r := range records[1:4] {
		require.Empty(t, r.RequestID)
		require.Zero(t, r.StartedAtUnixUs)
		require.Empty(t, r.PeerAddr)
		require.Empty(t, r.ClientIPSource)
	}
	require.Equal(t, id, records[4].RequestID)
	require.Equal(t, "trusted_proxy", records[4].ClientIPSource)
	require.Equal(t, forwarded.PeerAddr, records[4].PeerAddr)
}

type echoAccessGeoIP struct{ fakeGeoIPProvider }

func (*echoAccessGeoIP) GetGeoInfo(ip net.IP) (*pkggeoip.GeoInfo, error) {
	return &pkggeoip.GeoInfo{Name: ip.String()}, nil
}

func TestAccessLogGeoUsesClientWithoutChangingWireAddress(t *testing.T) {
	previous := sharedAccessLogGeoInstance
	sharedAccessLogGeoInstance = &echoAccessGeoIP{}
	t.Cleanup(func() { sharedAccessLogGeoInstance = previous })

	const direct = " [::ffff:192.0.2.1]:443 "
	logs := []protocol.NodeAccessLog{
		{RemoteAddr: direct, PeerAddr: direct},
		{RemoteAddr: "[2001:db8::2]:80", PeerAddr: "192.0.2.7", ForwardedClientIP: true},
		{RemoteAddr: "invalid", PeerAddr: "invalid"},
		{PeerAddr: "192.0.2.1", ForwardedClientIP: true},
	}
	rows, err := projectTestLogs(t.Context(), &cpnode.OpenFlareNode{NodeID: "edge"}, logs, time.Now())
	require.NoError(t, err)
	require.Len(t, rows, len(logs))
	require.Equal(t, "[::ffff:192.0.2.1]:443", rows[0].RemoteAddr)
	require.Equal(t, "192.0.2.1", rows[0].Region)
	require.Equal(t, "192.0.2.1", rows[0].PeerAddr)
	require.Equal(t, "peer", rows[0].ClientIPSource)
	require.Equal(t, "2001:db8::2", rows[1].Region)
	require.Equal(t, "192.0.2.7", rows[1].PeerAddr)
	require.Equal(t, "trusted_proxy", rows[1].ClientIPSource)
	for _, row := range rows[2:] {
		require.Empty(t, row.Region)
		require.Empty(t, row.PeerAddr)
		require.Empty(t, row.ClientIPSource)
	}
}

func TestBuildNodeAccessLogRecordsConfirmsPublishedSite(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, dialect string, conn *gorm.DB) {
		now := time.Now().UTC()
		ctx := t.Context()
		edge := &cpnode.OpenFlareNode{NodeID: "edge", NodeType: nodeTypeEdge, Engine: enginePingora}
		const snapshot = `{"routes":[
            {"id":1,"domains":["*.example.test"],"enabled":true,"pages_deployment":{"project_id":19}},
            {"id":2,"domains":["a.example.test","duplicate.example.test"],"enabled":true},
            {"id":3,"domains":["duplicate.example.test"],"enabled":true},
            {"id":4,"domains":["disabled.test"],"enabled":false,"pages_deployment":{"project_id":23}}
        ]}`
		payload, err := edgeconfig.Encode(snapshot, "[]")
		require.NoError(t, err)
		digest := resourceDigest(payload)
		release := fixtures.ConfigVersion{Version: "site-one-" + dialect, Engine: enginePingora, IsActive: true, ReleaseSequence: 7,
			PayloadChecksum: digest, Checksum: digest, SnapshotJSON: snapshot, SupportFilesJSON: "[]", CreatedBy: "test"}
		require.NoError(t, conn.Create(&release).Error)
		match := func(host string, id uint64) protocol.NodeAccessLog {
			return protocol.NodeAccessLog{Host: host, RequestID: "0123456789abcdef0123456789abcdef",
				SiteMatch: &protocol.SiteMatch{RouteID: id, ReleaseSequence: 7, PayloadChecksum: digest}}
		}
		valid := match("A.example.test.", 2)
		noID := match(valid.Host, 2)
		noID.RequestID = ""
		badDigest := match(valid.Host, 2)
		badDigest.SiteMatch.PayloadChecksum = strings.Repeat("d", 64)
		stale := match(valid.Host, 2)
		stale.SiteMatch.ReleaseSequence--
		records, err := projectTestLogs(ctx, edge, []protocol.NodeAccessLog{
			valid, noID, badDigest, stale, {}, match(valid.Host, 1), match("b.c.example.test", 1),
			match("duplicate.example.test", 1), match("duplicate.example.test", 2), match("disabled.test", 4),
			match("b.example.test", 1),
		}, now)
		require.NoError(t, err)
		require.Len(t, records, 11)
		require.EqualValues(t, 2, records[0].SiteRouteID)
		require.Equal(t, digest, records[0].SitePayloadChecksum)
		require.EqualValues(t, 7, records[0].SiteReleaseSequence)
		require.EqualValues(t, 1, records[10].SiteRouteID)
		for _, r := range records[1:10] {
			require.Zero(t, r.SiteRouteID)
			require.Zero(t, r.SiteReleaseSequence)
			require.Empty(t, r.SitePayloadChecksum)
		}
		meta, err := publication.ActiveSiteMetadata(ctx)
		require.NoError(t, err)
		projects, err := publication.PublishedPagesProjects(ctx, meta)
		require.NoError(t, err)
		require.Equal(t, map[uint]struct{}{19: {}}, projects)

		checkUnknown := func(node *cpnode.OpenFlareNode) {
			t.Helper()
			logs, err := projectTestLogs(ctx, node, []protocol.NodeAccessLog{valid}, now)
			require.NoError(t, err)
			require.Len(t, logs, 1)
			require.Equal(t, valid.RequestID, logs[0].RequestID)
			require.Zero(t, logs[0].SiteRouteID)
		}
		checkUnknown(&cpnode.OpenFlareNode{NodeID: "other", Engine: enginePingora})
		edge.QuarantinedAt = &now
		checkUnknown(edge)
		edge.QuarantinedAt = nil
		require.NoError(t, conn.Model(&release).Update("is_active", false).Error)
		checkUnknown(edge)
		release.Version = "site-two-" + dialect
		release.IsActive = true
		release.ReleaseSequence++
		release.SnapshotJSON = strings.Replace(snapshot, `"id":2`, `"id":5`, 1)
		next, err := edgeconfig.Encode(release.SnapshotJSON, "[]")
		require.NoError(t, err)
		release.PayloadChecksum = resourceDigest(next)
		release.Checksum = release.PayloadChecksum
		require.NoError(t, conn.Create(&release).Error)
		checkUnknown(edge)
		valid.SiteMatch = &protocol.SiteMatch{RouteID: 5, ReleaseSequence: release.ReleaseSequence, PayloadChecksum: release.PayloadChecksum}
		updated, err := projectTestLogs(ctx, edge, []protocol.NodeAccessLog{valid}, now)
		require.NoError(t, err)
		require.Len(t, updated, 1)
		require.EqualValues(t, 5, updated[0].SiteRouteID)

		// A matching claim and published metadata cannot legitimize an
		// inconsistent payload. Keep request evidence without site attribution.
		require.NoError(t, conn.Model(&release).Update("is_active", false).Error)
		release.Version = "site-bad-" + dialect
		release.IsActive = true
		release.ReleaseSequence++
		release.SnapshotJSON = snapshot
		require.NoError(t, conn.Create(&release).Error)
		valid.SiteMatch = &protocol.SiteMatch{RouteID: 2, ReleaseSequence: release.ReleaseSequence, PayloadChecksum: release.PayloadChecksum}
		checkUnknown(edge)
	})
}

func TestBuildNodeAccessLogRecordsBoundsDetections(t *testing.T) {
	now := time.Now().UTC()
	edge := &cpnode.OpenFlareNode{NodeID: "edge", NodeType: nodeTypeEdge, Engine: enginePingora}
	const id = "0123456789abcdef0123456789abcdef"
	event := protocol.DetectionEvent{EventID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", FlowID: 7, Reason: "policy"}
	another := protocol.DetectionEvent{EventID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", FlowID: 8}
	overloaded := make([]protocol.DetectionEvent, 33)
	for i := range overloaded {
		overloaded[i].EventID = fmt.Sprintf("%032x", i+1)
	}
	log := protocol.NodeAccessLog{RequestID: id, WAF: &protocol.WAFAudit{WAFAuditSummary: protocol.WAFAuditSummary{Action: "observed"}},
		Detections: &protocol.DetectionBatch{Events: []protocol.DetectionEvent{event, another}}}
	malformed := log
	malformed.Detections = &protocol.DetectionBatch{Events: []protocol.DetectionEvent{event, event, {EventID: id}, {EventID: "bad"},
		{EventID: "cccccccccccccccccccccccccccccccc", Reason: strings.Repeat("c", 49)}, another}}
	tooMany := log
	tooMany.Detections = &protocol.DetectionBatch{Events: overloaded}
	legacy := log
	legacy.RequestID = ""
	missing := log
	missing.WAF = nil
	rows, err := projectTestLogs(t.Context(), edge, []protocol.NodeAccessLog{log, legacy, missing, malformed, tooMany}, now)
	require.NoError(t, err)
	require.Len(t, rows, 5)
	require.Equal(t, "observed", rows[0].WAFAction)
	require.Len(t, rows[0].SecurityEvents, 2)
	require.Zero(t, rows[0].DetectionsTruncated)
	require.Empty(t, rows[1].SecurityEvents)
	require.Empty(t, rows[2].SecurityEvents)
	require.Equal(t, rows[0].SecurityEvents, rows[3].SecurityEvents)
	require.EqualValues(t, 1, rows[3].DetectionsTruncated)
	require.Len(t, rows[4].SecurityEvents, 32)
	require.EqualValues(t, 32, rows[4].DetectionCount)
	require.EqualValues(t, 1, rows[4].DetectionsTruncated)
}

func TestBuildNodeAccessLogRecordsPreservesBytesSent(t *testing.T) {
	reportedAt := time.Date(2026, 7, 12, 10, 0, 0, 0, time.UTC)

	records, err := projectTestLogs(context.Background(), &cpnode.OpenFlareNode{NodeID: "node-a"}, []protocol.NodeAccessLog{
		{
			LoggedAtUnix: reportedAt.Unix(),
			RemoteAddr:   "203.0.113.10",
			Host:         "api.example.com",
			Path:         "/v1/ping",
			StatusCode:   200,
			BytesSent:    4096,
		},
	}, reportedAt)
	if err != nil {
		t.Fatalf("projectTestLogs() error = %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("expected one access log record, got %d", len(records))
	}
	if records[0].BytesSent != 4096 {
		t.Fatalf("BytesSent = %d, want 4096", records[0].BytesSent)
	}
}

func TestBuildNodeAccessLogRecordsBoundsTextByRune(t *testing.T) {
	t.Parallel()
	path := "/" + strings.Repeat("图", accessLogPathMaxLength-2) + "🧭"
	ua := strings.Repeat("β", accessLogUserAgentMaxLength-2)
	entry := protocol.NodeAccessLog{
		Path:        "\u3000" + path + "suffix?private",
		UserAgent:   " " + ua + "\xff\xfeextra",
		CacheStatus: "  HIT\u00a0",
	}
	rows, err := buildAccessRecords(t.Context(), "edge", []protocol.NodeAccessLog{entry}, time.Now(), nil, false, false)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, path, rows[0].Path)
	require.Equal(t, ua+"\uFFFD\uFFFD", rows[0].UserAgent)
	require.Equal(t, "HIT", rows[0].CacheStatus)
}

func TestBuildNodeAccessLogRecordsPreservesWAFDecisionAndStripsQuery(t *testing.T) {
	audit := &protocol.WAFAudit{
		WAFAuditSummary: protocol.WAFAuditSummary{
			Action: "blocked", FlowName: "Primary", FlowID: 2, FlowNodeID: "attack-protection", AttackGroupID: 3,
			Rules: []protocol.WAFRuleMatch{{ID: 934180, Category: "template_injection", Message: "SSTI Attack", Level: "strict"}},
		},
		Request: &protocol.WAFRequestPreview{Message: "GET /search?q=term HTTP/1.1\r\nhost: example.test\r\n\r\n"},
	}
	records, err := projectTestLogs(context.Background(), &cpnode.OpenFlareNode{NodeID: "edge-a"}, []protocol.NodeAccessLog{
		{Path: "/search?q=private", WAF: audit, StatusCode: 403},
	}, time.Now())
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, "blocked", records[0].WAFAction)
	require.Equal(t, "/search", records[0].Path)
	var decoded protocol.WAFAudit
	require.NoError(t, json.Unmarshal([]byte(records[0].WAFAudit), &decoded))
	require.Equal(t, audit.WAFAuditSummary, decoded.WAFAuditSummary)
	require.Nil(t, decoded.Request)
	require.NotEmpty(t, audit.Request.Message, "projecting a summary must not mutate the incoming batch")
}

func TestPresetBlockRequiresCompleteMatchingPrimary(t *testing.T) {
	const wire = `{"request_id":"11111111111111111111111111111111","status_code":403,
		"waf":{"action":"blocked","reason":"attack_protection","flow_id":7,"flow_node_id":"first","attack_group_id":9,
		"rules":[{"id":71,"level":"balanced"}],"inspection_status":"complete","score_complete":true,
		"actual_action":"block","candidate_decision":"block","decision_branch":"scoring","raw_units":70,"raw_block_boundary":70},
		"detections":{"truncated":false,"events":[{"event_id":"22222222222222222222222222222222","flow_id":7,"flow_node_id":"first",
		"reason":"attack_protection","attack_group_id":9,"rule_id":71,"rule_level":"balanced","effective_attack_rule":true}]}}`
	for name, edit := range map[string]func(*protocol.WAFAudit, *protocol.DetectionBatch){
		"valid":               func(_ *protocol.WAFAudit, _ *protocol.DetectionBatch) {},
		"old":                 func(_ *protocol.WAFAudit, b *protocol.DetectionBatch) { b.Events[0].EffectiveAttackRule = nil },
		"denied":              func(_ *protocol.WAFAudit, b *protocol.DetectionBatch) { b.Events[0].EffectiveAttackRule = new(false) },
		"partial":             func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.InspectionStatus = "partial" },
		"unchecked":           func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.InspectionStatus = "" },
		"incomplete":          func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.ScoreComplete = new(false) },
		"unknown":             func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.ScoreComplete = nil },
		"conflicting failure": func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.InspectionFailureReason = "unavailable" },
		"no boundary":         func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.RawBlockBoundary = 0 },
		"policy":              func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.DecisionBranch = "failure_policy" },
		"pass":                func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.ActualAction = "pass" },
		"no candidate":        func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.CandidateDecision = "" },
		"observe":             func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.Action = "observed" },
		"below":               func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.RawUnits-- },
		"no rules":            func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.Rules = nil },
		"rule":                func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.Rules[0].ID++ },
		"level":               func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.Rules[0].Level = "strict" },
		"other node":          func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.FlowNodeID = "second" },
		"other flow":          func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.FlowID++ },
		"other group":         func(a *protocol.WAFAudit, _ *protocol.DetectionBatch) { a.AttackGroupID++ },
		"truncated":           func(_ *protocol.WAFAudit, b *protocol.DetectionBatch) { b.Truncated = true },
		"duplicate":           func(_ *protocol.WAFAudit, b *protocol.DetectionBatch) { b.Events = append(b.Events, b.Events[0]) },
		"secondary": func(_ *protocol.WAFAudit, b *protocol.DetectionBatch) {
			b.Events = append([]protocol.DetectionEvent{{EventID: strings.Repeat("3", 32), Reason: "policy"}}, b.Events...)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var item protocol.NodeAccessLog
			require.NoError(t, json.Unmarshal([]byte(wire), &item))
			edit(item.WAF, item.Detections)
			rows, err := projectTestLogs(t.Context(), &cpnode.OpenFlareNode{NodeID: "test-edge"}, []protocol.NodeAccessLog{item}, time.Now())
			require.NoError(t, err)
			require.NotEmpty(t, rows[0].SecurityEvents)
			for i, event := range rows[0].SecurityEvents {
				if name == "valid" && i == 0 {
					require.Equal(t, new(true), event.EffectiveAttackRule)
				} else {
					require.Nil(t, event.EffectiveAttackRule)
				}
			}
		})
	}
}
