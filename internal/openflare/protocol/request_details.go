// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package protocol

import (
	"bytes"
	"encoding/json"

	"github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

const (
	maxDetailUpload      = 256 << 10
	maxDetailAttachments = 32
)

type detailKey struct{ batch, request string }

// AccessLogDetails holds optional attachments, separate from all immutable
// batch digests. Unexported payloads never reappear in marshalled heartbeats.
type AccessLogDetails struct {
	projections map[detailKey]string
}

// String omits even projected values from ordinary diagnostic output.
func (AccessLogDetails) String() string { return "[request details omitted]" }

// GoString also protects Go-syntax diagnostics.
func (a AccessLogDetails) GoString() string { return a.String() }

// UnmarshalJSON treats invalid optional data as absent. An attachment cannot
// prevent a valid summary from being processed, even if the envelope is wrong.
func (a *AccessLogDetails) UnmarshalJSON(data []byte) error {
	a.projections = nil
	if len(data) <= maxDetailUpload {
		a.projections = decodeAttachments(data)
	}
	return nil
}

func decodeAttachments(data []byte) map[detailKey]string {
	dec := json.NewDecoder(bytes.NewReader(data))
	if start, err := dec.Token(); err != nil || start != json.Delim('[') {
		return nil
	}
	byID := make(map[detailKey]string)
	for i := 0; dec.More(); i++ {
		var raw json.RawMessage
		if i >= maxDetailAttachments || dec.Decode(&raw) != nil {
			return nil
		}
		var v struct {
			BatchID   string `json:"batch_id"`
			RequestID string `json:"request_id"`
			analytics.RequestProjection
		}
		const envelopeBytes = 256
		const idLength = 32
		if len(raw) > analytics.MaxRequestProjectionBytes+envelopeBytes ||
			json.Unmarshal(raw, &v) != nil || len(v.BatchID) != idLength || len(v.RequestID) != idLength {
			continue
		}
		key := detailKey{v.BatchID, v.RequestID}
		if _, duplicate := byID[key]; duplicate {
			byID[key] = ""
			continue
		}
		byID[key] = v.Canonical()
	}
	return byID
}

// Projection returns only a single matching, canonical observation for an
// already authenticated batch. The caller also checks site scope and policy.
func (a *AccessLogDetails) Projection(batch *AccessLogBatch, requestID string) string {
	if a == nil || batch == nil {
		return ""
	}
	content := a.projections[detailKey{batch.BatchID, requestID}]
	if content == "" {
		return ""
	}
	found := false
	for i := range batch.Logs {
		log := &batch.Logs[i]
		if log.RequestID != requestID {
			continue
		}
		if found || log.DetailState != DetailCollected || log.WAF == nil || (log.WAF.Action != "observed" && log.WAF.Action != "blocked") {
			return ""
		}
		found = true
	}
	if !found {
		return ""
	}
	return content
}
