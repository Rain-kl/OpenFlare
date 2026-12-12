// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package analytics

import (
	"encoding/json"
	"strconv"
	"strings"

	"golang.org/x/net/http/httpguts"
)

// MaxRequestProjectionBytes also bounds the encoded representation, including
// field names, JSON syntax and escaping, not just the observed value lengths.
const MaxRequestProjectionBytes = 24 << 10

// ProjectedHeader keeps repeated names and distinguishes withheld values.
type ProjectedHeader struct {
	Name  string  `json:"name"`
	Value *string `json:"value" extensions:"x-nullable"`
}

// RequestProjection is a typed representation, never a raw request.
type RequestProjection struct {
	ExpiresAtUnixUs  int64             `json:"-"`
	Headers          []ProjectedHeader `json:"headers"`
	HeadersTruncated bool              `json:"headers_truncated"`
	BodyState        string            `json:"body_state"`
	Body             *string           `json:"body"`
}

// Canonical returns a fresh encoding of the approved fields only. The same
// check is used at ingestion and when opening a stored projection.
func (p RequestProjection) Canonical() string {
	const (
		maxFields      = 128
		headerBudget   = 16 << 10
		separatorBytes = 4
	)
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
	raw, err := json.Marshal(p)
	if err != nil || len(raw) > MaxRequestProjectionBytes {
		return ""
	}
	return string(raw)
}

func (h ProjectedHeader) valid() bool {
	const maxValue = 1024
	if !httpguts.ValidHeaderFieldName(h.Name) || strings.ToLower(h.Name) != h.Name {
		return false
	}
	if h.Value == nil {
		return true
	}
	v := *h.Value
	if len(v) > maxValue {
		return false
	}
	switch h.Name {
	case "content-length":
		n, err := strconv.ParseUint(v, 10, 64)
		return err == nil && strconv.FormatUint(n, 10) == v
	case "content-type":
		switch v {
		case "application/json", "application/x-www-form-urlencoded", "application/octet-stream", "multipart/form-data", "text/plain", "text/html", "application/problem+json":
			return true
		}
	case "dnt":
		return v == "0" || v == "1"
	case "accept-encoding", "content-encoding", "transfer-encoding":
		for token := range strings.SplitSeq(v, ",") {
			switch strings.Trim(token, " \t") {
			case "gzip", "deflate", "br", "zstd", "identity", "chunked":
			default:
				return false
			}
		}
		return true
	}
	return false
}

func (p *RequestProjection) normalizeBody() bool {
	const maxBody = 8 << 10
	switch p.BodyState {
	case "absent", "not_observed", "over_limit", "withheld":
		return p.Body == nil
	case "projected":
		if p.Body == nil || len(*p.Body) > maxBody {
			return false
		}
	default:
		return false
	}
	var fields map[string]string
	if json.Unmarshal([]byte(*p.Body), &fields) != nil || len(fields) == 0 {
		return false
	}
	for k, v := range fields {
		if !validProjectedField(k, v) {
			return false
		}
	}
	if _, omitted := fields["_omitted"]; omitted && len(fields) == 1 {
		return false
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return false
	}
	body := string(raw)
	p.Body = &body
	return true
}

func validProjectedField(key, v string) bool {
	const maxPage = 1_000_000
	switch key {
	case "page", "limit", "offset", "size", "per_page":
		n, err := strconv.ParseUint(v, 10, 32)
		return err == nil && n <= maxPage && strconv.FormatUint(n, 10) == v
	case "order":
		return v == "asc" || v == "desc"
	case "format":
		return v == "json" || v == "xml" || v == "csv" || v == "html"
	case "_omitted":
		return v == "[REDACTED]"
	}
	return false
}
