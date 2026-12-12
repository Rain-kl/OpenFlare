// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/stretchr/testify/require"
)

func TestBuildNodeAccessLogRecordsUTCMicroseconds(t *testing.T) {
	reported := time.Date(2026, 7, 12, 8, 1, 0, 123456789, time.FixedZone("local", 8*60*60))
	const wire = `{"access_logs":[{"logged_at_unix":1783814399,"logged_at_unix_us":1783814399999999,"started_at_unix_us":1783814399000001}],"buffered":[{"access_logs":[{"logged_at_unix":1783814400},{"logged_at_unix":1783814400,"logged_at_unix_us":1783814399999999},{"logged_at_unix_us":1783814400000001},{"logged_at_unix_us":9223372036854775807},{"logged_at_unix":9223372036854775807}]}]}`
	var payload protocol.NodePayload
	require.NoError(t, json.Unmarshal([]byte(wire), &payload))
	require.Equal(t, int64(1783814399000001), payload.AccessLogs[0].StartedAtUnixUs)
	records, err := buildNodeAccessLogRecords(context.Background(), "edge-a", payload.AccessLogs, payload.Buffered, reported)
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
	records, err := buildNodeAccessLogRecords(t.Context(), "edge", []protocol.NodeAccessLog{base, invalid, legacy, zero},
		[]protocol.BufferedObservabilityRecord{{AccessLogs: []protocol.NodeAccessLog{forwarded}}}, now)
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

func TestBuildNodeAccessLogRecordsPreservesBytesSent(t *testing.T) {
	reportedAt := time.Date(2026, 7, 12, 10, 0, 0, 0, time.UTC)

	records, err := buildNodeAccessLogRecords(context.Background(), "node-a", []protocol.NodeAccessLog{
		{
			LoggedAtUnix: reportedAt.Unix(),
			RemoteAddr:   "203.0.113.10",
			Host:         "api.example.com",
			Path:         "/v1/ping",
			StatusCode:   200,
			BytesSent:    4096,
		},
	}, nil, reportedAt)
	if err != nil {
		t.Fatalf("buildNodeAccessLogRecords() error = %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("expected one access log record, got %d", len(records))
	}
	if records[0].BytesSent != 4096 {
		t.Fatalf("BytesSent = %d, want 4096", records[0].BytesSent)
	}
}

func TestBuildNodeAccessLogRecordsPreservesWAFDecisionAndStripsQuery(t *testing.T) {
	audit := &protocol.WAFAudit{
		WAFAuditSummary: protocol.WAFAuditSummary{
			Action: "blocked", FlowName: "Primary", FlowID: 2, FlowNodeID: "attack-protection", AttackGroupID: 3,
			Rules: []protocol.WAFRuleMatch{{ID: 934180, Category: "template_injection", Message: "SSTI Attack", Level: "strict"}},
		},
		Request: &protocol.WAFRequestPreview{Message: "GET /search?q=term HTTP/1.1\r\nhost: example.test\r\n\r\n"},
	}
	records, err := buildNodeAccessLogRecords(context.Background(), "edge-a", []protocol.NodeAccessLog{
		{Path: "/search?q=private", WAF: audit, StatusCode: 403},
	}, nil, time.Now())
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, "blocked", records[0].WAFAction)
	require.Equal(t, "/search", records[0].Path)
	var decoded protocol.WAFAudit
	require.NoError(t, json.Unmarshal([]byte(records[0].WAFAudit), &decoded))
	require.Equal(t, audit, &decoded)

	message := strings.Repeat("x", wafRequestPreviewBytes-1) + "文"
	audit.Request.Message = message
	_, encoded, err := serializeWAFAudit(audit)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(encoded), &decoded))
	require.Equal(t, message[:wafRequestPreviewBytes-1], decoded.Request.Message)
	require.True(t, decoded.Request.Truncated)
	require.Equal(t, message, audit.Request.Message)
}
