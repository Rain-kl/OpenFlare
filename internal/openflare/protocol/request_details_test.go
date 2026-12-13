// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package protocol

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	detailBatch   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	detailRequest = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	detailEntry   = `{"batch_id":"` + detailBatch + `","request_id":"` + detailRequest + `","headers":[{"name":"cookie","value":null},{"name":"cookie","value":null},{"name":"content-type","value":"application/json"}],"headers_truncated":true,"body_state":"projected","body":"{\"page\":\"53\",\"_omitted\":\"[REDACTED]\"}"}`
)

func detailPayload(t *testing.T, extras string) NodePayload {
	t.Helper()
	input := `{"access_log_batches":[{"batch_id":"` + detailBatch + `","issued_at":111,"logs":[{"request_id":"` + detailRequest + `","detail_state":"collected","waf":{"action":"observed"}}]}],"access_log_details":` + extras + `}`
	var payload NodePayload
	require.NoError(t, json.Unmarshal([]byte(input), &payload))
	require.Len(t, payload.AccessLogBatches, 1)
	return payload
}

func TestAccessDetailAttachmentAssociation(t *testing.T) {
	item := strings.Replace(detailEntry, `"batch_id"`, `"unknown":"PRIVATE","batch_id"`, 1)
	p := detailPayload(t, "["+item+"]")
	b := &p.AccessLogBatches[0]
	detail := p.AccessLogDetails.Projection(b, detailRequest)
	require.Equal(t, 2, strings.Count(detail, `"name":"cookie","value":null`))
	require.Contains(t, detail, `"headers_truncated":true`)
	require.Contains(t, detail, "53")
	require.NotContains(t, detail, "PRIVATE")
	echoed, err := json.Marshal(p)
	require.NoError(t, err)
	require.NotContains(t, string(echoed), "cookie")
	require.NotContains(t, fmt.Sprintf("%+v %#v", p.AccessLogDetails, p.AccessLogDetails), "cookie")
	require.Empty(t, p.AccessLogDetails.Projection(b, detailBatch))
	other := *b
	other.BatchID = detailRequest
	require.Empty(t, p.AccessLogDetails.Projection(&other, detailRequest))
	b.Logs[0].DetailState = DetailNotObserved
	require.Empty(t, p.AccessLogDetails.Projection(b, detailRequest))
	b.Logs[0].DetailState = DetailCollected
	b.Logs[0].WAF.Action = "blocked"
	require.Equal(t, detail, p.AccessLogDetails.Projection(b, detailRequest))
	b.Logs = append(b.Logs, b.Logs[0])
	require.Empty(t, p.AccessLogDetails.Projection(b, detailRequest))
}

func TestAccessDetailItemsStayIndependent(t *testing.T) {
	t.Parallel()
	const secondID = "cccccccccccccccccccccccccccccccc"
	second := strings.NewReplacer(detailRequest, secondID, "53", "17").Replace(detailEntry)
	// A partial item must not inherit identifiers or fields from either neighbor.
	raw := "[" + detailEntry + `,{"headers":[],"body_state":"absent"},` + second + "]"
	var details AccessLogDetails
	require.NoError(t, json.Unmarshal([]byte(raw), &details))
	require.Len(t, details.projections, 2)
	require.Contains(t, details.projections[detailKey{detailBatch, detailRequest}], "53")
	require.Contains(t, details.projections[detailKey{detailBatch, secondID}], "17")

	// A reused receiver must not retain old details or publish an over-limit prefix.
	for _, replacement := range []string{"[]", "{}", "[" + detailEntry + strings.Repeat(",null", maxDetailAttachments) + "]"} {
		require.NoError(t, json.Unmarshal([]byte(raw), &details))
		require.NoError(t, json.Unmarshal([]byte(replacement), &details))
		require.Empty(t, details.projections)
	}
}

func TestAccessDetailRejectionNeverChangesReceiptIdentity(t *testing.T) {
	original := detailPayload(t, "null")
	expected := original.AccessLogBatches[0].Digest
	require.NotEmpty(t, expected)
	check := func(payload string) {
		t.Helper()
		p := detailPayload(t, payload)
		batch := &p.AccessLogBatches[0]
		require.Equal(t, expected, batch.Digest)
		require.Empty(t, p.AccessLogDetails.Projection(batch, detailRequest))
	}
	check("null")
	check(`{"unexpected":"PRIVATE"}`)
	check("[" + detailEntry + "," + detailEntry + "]")
	check("[" + detailEntry + "," + strings.Repeat("null,", maxDetailAttachments-1) + "null]")
	check("[" + detailEntry + "," + strings.Repeat(" ", maxDetailUpload) + "null]")
	for _, pair := range [][2]string{
		{`"cookie","value":null`, `"authorization","value":"PRIVATE"`},
		{`"cookie","value":null`, `"x-custom","value":"PRIVATE"`},
		{`"content-type","value":"application/json"`, `"content-type","value":"application/json; token=PRIVATE"`},
		{`"content-type","value":"application/json"`, `"content-length","value":"0012"`},
		{`"content-type","value":"application/json"`, `"content-encoding","value":"gzip, PRIVATE"`},
		{"cookie", strings.Repeat("a", 16<<10)},
		{"cookie", "invalid name"},
		{"projected", "absent"},
		{"page", "password"},
		{"53", "PRIVATE"},
		{"53", "1000001"},
		{"[REDACTED]", "PRIVATE"},
	} {
		altered := strings.Replace(detailEntry, pair[0], pair[1], 1)
		require.NotEqual(t, detailEntry, altered)
		check("[" + altered + "]")
	}
}
