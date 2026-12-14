// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package analytics

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/http/httpguts"
)

const (
	// MaxRequestProjectionBytes bounds the plaintext canonical JSON projection
	// so encrypted storage always stays within MaxStoredRequestDetailBytes.
	MaxRequestProjectionBytes = 96_000
	// MaxStoredRequestDetailBytes matches the encrypted detail_json CHECK limit across all log stores.
	MaxStoredRequestDetailBytes = 128 << 10
)

// ProjectedHeader preserves repeated HTTP header names and raw values.
type ProjectedHeader struct {
	Name  string  `json:"name"`
	Value *string `json:"value" extensions:"x-nullable"`
}

// RequestProjection holds the bounded, unredacted request query, headers, and body.
type RequestProjection struct {
	ExpiresAtUnixUs  int64             `json:"-"`
	Query            string            `json:"query,omitempty"`
	QueryTruncated   bool              `json:"query_truncated,omitempty"`
	Headers          []ProjectedHeader `json:"headers"`
	HeadersTruncated bool              `json:"headers_truncated"`
	BodyState        string            `json:"body_state"`
	Body             *string           `json:"body"`
	BodyEncoding     string            `json:"body_encoding,omitempty"`
	BodyTruncated    bool              `json:"body_truncated,omitempty"`
}

// Canonical validates structure and bounds, returning a canonical JSON string
// with all query, header, and body values preserved verbatim.
func (p RequestProjection) Canonical() string {
	const (
		maxQueryBytes  = 16 << 10
		maxFields      = 128
		headerBudget   = 24 << 10
		separatorBytes = 4
	)
	if !utf8.ValidString(p.Query) || len(p.Query) > maxQueryBytes {
		return ""
	}
	if p.Headers == nil || len(p.Headers) > maxFields {
		return ""
	}
	remaining := headerBudget
	for _, h := range p.Headers {
		remaining -= len(h.Name) + separatorBytes
		if h.Value != nil {
			remaining -= len(*h.Value)
		}
		if remaining < 0 || !h.valid() {
			return ""
		}
	}
	if !p.normalizeBody() {
		return ""
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p); err != nil {
		return ""
	}
	raw := bytes.TrimSuffix(buf.Bytes(), []byte{'\n'})
	if len(raw) > MaxRequestProjectionBytes {
		return ""
	}
	return string(raw)
}

func (h ProjectedHeader) valid() bool {
	if !httpguts.ValidHeaderFieldName(h.Name) || strings.ToLower(h.Name) != h.Name {
		return false
	}
	if h.Value == nil {
		return true
	}
	return utf8.ValidString(*h.Value)
}

func (p *RequestProjection) normalizeBody() bool {
	const maxBody = 90_000
	switch p.BodyState {
	case "absent", "not_observed", "withheld":
		return p.Body == nil && p.BodyEncoding == "" && !p.BodyTruncated
	case "over_limit":
		return p.Body == nil && p.BodyEncoding == ""
	case "projected":
		if p.Body == nil || len(*p.Body) > maxBody || !utf8.ValidString(*p.Body) {
			return false
		}
	default:
		return false
	}
	switch p.BodyEncoding {
	case "", "utf8":
		p.BodyEncoding = ""
	case "base64":
		if _, err := base64.StdEncoding.DecodeString(*p.Body); err != nil {
			return false
		}
	default:
		return false
	}
	return true
}
