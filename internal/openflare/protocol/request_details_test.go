// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package protocol

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	detailBatch   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	detailRequest = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	detailEntry   = `{"batch_id":"` + detailBatch + `","request_id":"` + detailRequest + `","query":"token=SECRET_Q&id=1","headers":[{"name":"cookie","value":"sid=SECRET_A"},{"name":"cookie","value":"csrf=SECRET_B"},{"name":"authorization","value":"Bearer JWT_SECRET"},{"name":"content-type","value":"application/json; charset=utf-8"}],"headers_truncated":true,"body_state":"projected","body":"{\"username\":\"admin\",\"password\":\"SECRET_PASS\"}"}`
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
	item := strings.Replace(detailEntry, `"batch_id"`, `"unknown":"IGNORED","batch_id"`, 1)
	p := detailPayload(t, "["+item+"]")
	b := &p.AccessLogBatches[0]
	detail := p.AccessLogDetails.Projection(b, detailRequest)
	require.Contains(t, detail, `"query":"token=SECRET_Q&id=1"`)
	require.Contains(t, detail, `"value":"sid=SECRET_A"`)
	require.Contains(t, detail, `"value":"csrf=SECRET_B"`)
	require.Contains(t, detail, `"value":"Bearer JWT_SECRET"`)
	require.Contains(t, detail, `"headers_truncated":true`)
	require.Contains(t, detail, `SECRET_PASS`)
	require.NotContains(t, detail, "IGNORED")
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
	second := strings.NewReplacer(detailRequest, secondID, "SECRET_PASS", "OTHER_PASS").Replace(detailEntry)
	// A partial item must not inherit identifiers or fields from either neighbor.
	raw := "[" + detailEntry + `,{"headers":[],"body_state":"absent"},` + second + "]"
	var details AccessLogDetails
	require.NoError(t, json.Unmarshal([]byte(raw), &details))
	require.Len(t, details.projections, 2)
	require.Contains(t, details.projections[detailKey{detailBatch, detailRequest}], "SECRET_PASS")
	require.Contains(t, details.projections[detailKey{detailBatch, secondID}], "OTHER_PASS")

	// A reused receiver must not retain old details or publish an over-limit prefix.
	for _, replacement := range []string{"[]", "{}", "[" + detailEntry + strings.Repeat(",null", maxDetailAttachments) + "]"} {
		require.NoError(t, json.Unmarshal([]byte(raw), &details))
		require.NoError(t, json.Unmarshal([]byte(replacement), &details))
		require.Empty(t, details.projections)
	}
}

func TestAccessDetailPreservesArbitraryValuesAndRejectsMalformedInput(t *testing.T) {
	original := detailPayload(t, "null")
	expected := original.AccessLogBatches[0].Digest
	require.NotEmpty(t, expected)

	// Binary base64 and long header values (>1 KiB) are accepted without redaction.
	b64Body := base64.StdEncoding.EncodeToString([]byte{0x1f, 0x8b, 0x08, 0x00, 0xff})
	longOrigin := "https://" + strings.Repeat("a", 2048) + ".example"
	fullEntry := fmt.Sprintf(`{"batch_id":%q,"request_id":%q,"headers":[{"name":"origin","value":%q},{"name":"x-custom","value":"raw"}],"headers_truncated":false,"body_state":"projected","body":%q,"body_encoding":"base64","body_truncated":true}`, detailBatch, detailRequest, longOrigin, b64Body)
	fullPayload := detailPayload(t, "["+fullEntry+"]")
	fullProj := fullPayload.AccessLogDetails.Projection(&fullPayload.AccessLogBatches[0], detailRequest)
	require.Contains(t, fullProj, longOrigin)
	require.Contains(t, fullProj, b64Body)
	require.Contains(t, fullProj, `"body_encoding":"base64"`)
	require.Contains(t, fullProj, `"body_truncated":true`)

	checkRejected := func(payload string) {
		t.Helper()
		p := detailPayload(t, payload)
		batch := &p.AccessLogBatches[0]
		require.Equal(t, expected, batch.Digest)
		require.Empty(t, p.AccessLogDetails.Projection(batch, detailRequest))
	}
	checkRejected("null")
	checkRejected(`{"unexpected":"IGNORED"}`)
	checkRejected("[" + detailEntry + "," + detailEntry + "]")
	checkRejected("[" + detailEntry + "," + strings.Repeat("null,", maxDetailAttachments-1) + "null]")
	checkRejected("[" + detailEntry + "," + strings.Repeat(" ", maxDetailUpload) + "null]")
	for _, pair := range [][2]string{
		{"cookie", strings.Repeat("a", 25<<10)},
		{"cookie", "invalid name"},
		{"projected", "absent"},
		{`"body_state":"projected"`, `"body_state":"projected","body_encoding":"invalid"`},
		{`"body_state":"projected"`, `"body_state":"projected","body_encoding":"base64"`},
	} {
		altered := strings.Replace(detailEntry, pair[0], pair[1], 1)
		require.NotEqual(t, detailEntry, altered)
		checkRejected("[" + altered + "]")
	}
}
