// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"fmt"
	"math"
	"net/netip"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

const (
	riskPending      = "pending"
	riskInsufficient = "insufficient"
	riskUnavailable  = "unavailable"
	riskScored       = "scored"
)

// IPAssessment describes a model result, never the WAF score of one request.
// Zero is a valid score; an absent assessment must keep both numbers nil.
type IPAssessment struct {
	ScanScore        int        `json:"scan_score,omitempty"`
	ScanHits         int        `json:"scan_hits,omitempty"`
	LegacyHits       int        `json:"legacy_hits,omitempty"`
	SeriesHits       int        `json:"series_hits,omitempty"`
	HTTPChecked      *int       `json:"http_checked,omitempty"`
	HTTPUnknown      int        `json:"http_unknown,omitempty"`
	HTTPHits         int        `json:"http_hits,omitempty"`
	UnattributedHits *int       `json:"unattributed_hits,omitempty"`
	WindowTruncated  bool       `json:"window_truncated,omitempty"`
	Episodes         *int       `json:"episodes,omitempty"`
	Eligible         int        `json:"eligible,omitempty"`
	Observed         int        `json:"observed,omitempty"`
	Status           string     `json:"status" enums:"pending,scored,insufficient,unavailable"`
	Score            *int       `json:"score" extensions:"x-nullable"`
	Confidence       *float64   `json:"confidence" extensions:"x-nullable"`
	ModelVersion     string     `json:"model_version,omitempty"`
	AssessedAt       *time.Time `json:"assessed_at,omitempty"`
}

// IPAssessmentReader resolves one page of authorized observations. The current
// consumer is the global administrator view; there is no tenant-facing lookup.
// This is a read contract, with no access to group membership or enforcement.
type IPAssessmentReader interface {
	Assessments(ctx context.Context, addresses []netip.Addr, asOf time.Time) (map[netip.Addr]IPAssessment, error)
}

// IPProfile joins one observed source address to its optional assessment.
type IPProfile struct {
	Summary    m.NodeAccessLogIPSummary
	Assessment IPAssessment
}

// IPProfiles resolves rows and counts against one active log backend.
func IPProfiles(ctx context.Context, q model.OpenFlareAccessLogQuery, reader IPAssessmentReader) ([]IPProfile, int64, error) {
	st, err := logstore.Active(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("select active log store: %w", err)
	}
	rows, err := st.AccessLogs.IPSummaries(ctx, q, time.Time{})
	if err != nil {
		return nil, 0, fmt.Errorf("read IP summaries: %w", err)
	}
	total, err := st.AccessLogs.CountIPSummaries(ctx, q)
	if err != nil {
		return nil, 0, fmt.Errorf("count IP summaries: %w", err)
	}
	return attachAssessments(ctx, rows, q.Until, reader), total, nil
}

func attachAssessments(ctx context.Context, rows []m.NodeAccessLogIPSummary, asOf time.Time, reader IPAssessmentReader) []IPProfile {
	out := make([]IPProfile, len(rows))
	addresses := make([]netip.Addr, 0, len(rows))
	for i, row := range rows {
		out[i].Summary = row
		out[i].Assessment.Status = riskPending
		addr, err := netip.ParseAddr(row.RemoteAddr)
		if err != nil || addr.Zone() != "" {
			out[i].Assessment.Status = riskInsufficient
			continue
		}
		addresses = append(addresses, addr.Unmap())
	}
	if reader == nil || len(addresses) == 0 {
		return out
	}
	const budget = 150 * time.Millisecond
	readCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	values, err := reader.Assessments(readCtx, addresses, asOf)
	for i, item := range out {
		if item.Assessment.Status == riskInsufficient {
			continue
		}
		addr, _ := netip.ParseAddr(item.Summary.RemoteAddr)
		if err != nil || readCtx.Err() != nil {
			out[i].Assessment.Status = riskUnavailable
			continue
		}
		if value, ok := values[addr.Unmap()]; ok {
			out[i].Assessment = validateAssessment(value, asOf)
		}
	}
	return out
}

// Above uses the same validity checks as profile reads. A missing assessment
// never matches, even when the administrator sets the threshold to zero.
func (a IPAssessment) Above(threshold int, asOf time.Time) bool {
	value := validateAssessment(a, asOf)
	// Older profiles lack route coverage, and an unconfirmed match can be
	// an obsolete publication as well as an unmatched host. Review only.
	if value.ScanHits > 0 && (value.UnattributedHits == nil || *value.UnattributedHits != 0) {
		return false
	}
	return value.LegacyHits == 0 && !value.WindowTruncated && value.Score != nil && *value.Score > threshold
}

func validateAssessment(a IPAssessment, asOf time.Time) IPAssessment {
	if a.Status == riskPending {
		return IPAssessment{Status: riskPending}
	}
	if a.Status == riskInsufficient {
		return IPAssessment{Status: riskInsufficient, HTTPUnknown: a.HTTPUnknown, WindowTruncated: a.WindowTruncated}
	}
	const maxScore = 100
	if a.Status != riskScored || a.ModelVersion == "" || a.AssessedAt == nil || a.AssessedAt.IsZero() || a.AssessedAt.After(asOf) ||
		a.Score == nil || *a.Score < 0 || *a.Score > maxScore || a.Confidence == nil || math.IsNaN(*a.Confidence) || *a.Confidence < 0 || *a.Confidence > 1 {
		return IPAssessment{Status: riskUnavailable}
	}
	return a
}
