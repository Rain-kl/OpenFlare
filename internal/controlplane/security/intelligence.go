// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package security

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

const (
	reviewWindow   = 30 * 24 * time.Hour
	reconcileEvery = 24 * time.Hour
)

// RequestReplay schedules the next full sweep when idle or paused without deleting prior reviews.
func RequestReplay(ctx context.Context) (bool, error) {
	return store.RequestReplay(ctx, time.Now().UTC().UnixMicro())
}

// AcquireAnalysisLease claims a single-active batch lease for ttl.
func AcquireAnalysisLease(ctx context.Context, token string, ttl time.Duration) (bool, error) {
	if token == "" || ttl <= 0 {
		return false, nil
	}
	now := time.Now().UTC()
	return store.AcquireAnalysisLease(ctx, token, now.UnixMicro(), now.Add(ttl).UnixMicro())
}

// RenewAnalysisLease refreshes the batch lease held by token.
func RenewAnalysisLease(ctx context.Context, token string, ttl time.Duration) (bool, error) {
	if token == "" || ttl <= 0 {
		return false, nil
	}
	return store.RenewAnalysisLease(ctx, token, time.Now().UTC().Add(ttl).UnixMicro())
}

// ReleaseAnalysisLease clears the batch lease held by token and optionally updates last_error.
func ReleaseAnalysisLease(ctx context.Context, token string, lastErr *string) error {
	if token == "" {
		return nil
	}
	return store.ReleaseAnalysisLease(ctx, token, lastErr)
}

// PauseAnalysis pauses batch processing while keeping checkpoints for resumption.
func PauseAnalysis(ctx context.Context) (bool, error) {
	return store.PauseAnalysis(ctx)
}

// ResumeAnalysis resumes paused batch processing from preserved checkpoints.
func ResumeAnalysis(ctx context.Context) (bool, error) {
	return store.ResumeAnalysis(ctx)
}

// AnalyzeNextPage recomputes each changed address from retained evidence.
// A daily sweep also picks up lower IDs committed late and expired evidence.
func AnalyzeNextPage(ctx context.Context) (bool, int, error) {
	more, consumed, _, err := AnalyzeNextPageWithLease(ctx, "")
	return more, consumed, err
}

// AnalyzeNextPageWithLease runs one assessment page and guards commit with leaseToken when non-empty.
func AnalyzeNextPageWithLease(ctx context.Context, leaseToken string) (bool, int, bool, error) {
	p, err := store.LoadProgress(ctx)
	if err != nil {
		return false, 0, false, err
	}
	if p.Paused {
		return false, 0, false, nil
	}
	st, err := logstore.Active(ctx)
	if err != nil {
		return false, 0, false, err
	}
	backend, err := st.Status.ActiveDatabase(ctx)
	if err != nil {
		return false, 0, false, err
	}
	// Start the sweep at the same precision persisted in StartedUs for later pages.
	now := time.Now().UTC().Truncate(time.Microsecond)
	if p.Backend != backend {
		p = store.IntelligenceProgress{
			ID:           p.ID,
			Revision:     p.Revision,
			Backend:      backend,
			Replaying:    p.Replaying,
			ReplayUs:     p.ReplayUs,
			Paused:       p.Paused,
			LeaseToken:   p.LeaseToken,
			LeaseUntilUs: p.LeaseUntilUs,
		}
	}
	if p.ThroughID == 0 {
		var prune int64
		if now.Sub(time.UnixMicro(p.RefreshedUs)) >= reconcileEvery {
			p.AfterID = 0
			p.RefreshedUs = now.UnixMicro()
			prune = now.Add(-reviewWindow).UnixMicro()
		}
		high, n, err := st.AccessLogs.AssessmentWindow(ctx, p.AfterID, now.Add(-reviewWindow))
		if err != nil {
			return false, 0, false, err
		}
		if n == 0 && prune == 0 {
			return false, 0, true, nil
		}
		p.ThroughID, p.Total, p.Processed, p.StartedUs, p.ElapsedUs = high, n, 0, now.UnixMicro(), 0
		if n == 0 {
			p.Replaying = false
		}
		committed, err := store.PublishAssessments(ctx, p, nil, prune, leaseToken)
		return n > 0 && committed, 0, committed, err
	}
	since := time.UnixMicro(p.StartedUs).UTC().Add(-reviewWindow)
	pageStart := time.Now()
	ips, err := st.AccessLogs.AssessmentSources(ctx, p.AfterID, p.ThroughID, p.LastIP, since)
	if err != nil {
		return false, 0, false, err
	}
	rows, consumed, err := assessSources(ctx, st.AccessLogs, ips, p.ThroughID, since)
	if err != nil {
		return false, 0, false, err
	}
	if consumed > 0 {
		p.LastIP = ips[consumed-1]
		p.Processed += int64(consumed)
		p.ElapsedUs += max(int64(1), time.Since(pageStart).Microseconds())
	}
	if consumed == 0 || p.Processed >= p.Total {
		p.Replaying = false
		p.AfterID, p.ThroughID, p.LastIP, p.Total = p.ThroughID, 0, "", p.Processed
	}
	committed, err := store.PublishAssessments(ctx, p, rows, 0, leaseToken)
	return p.ThroughID != 0 && committed, consumed, committed, err
}

// Commit a bounded prefix even when every address on this page is busy.
// Only the final single-source query may truncate its observation window.
func assessSources(ctx context.Context, logs logstore.AccessLogStore, ips []string, high uint64, since time.Time) ([]store.AssessmentRow, int, error) {
	var counts map[string]uint64
	for ; len(ips) > 0; ips = ips[:len(ips)/2] {
		var observed uint64
		keys := make([]string, 0, len(ips))
		for _, raw := range ips {
			ip, err := netip.ParseAddr(raw)
			if err != nil || ip.Zone() != "" {
				continue
			}
			observed += counts[raw]
			keys = append(keys, raw)
			if ip.Is4() {
				keys = append(keys, "::ffff:"+raw)
			}
			if ip.Is4In6() {
				keys = append(keys, ip.Unmap().String())
			}
		}
		if len(keys) == 0 {
			return nil, len(ips), nil
		}
		// Distinct raw IPs give a lower bound: never double-count mapped aliases.
		if len(ips) > 1 && observed > logstore.AssessmentRequestLimit {
			continue
		}
		requests, truncated, err := logs.AssessmentRequests(ctx, keys, high, since, len(ips) == 1)
		if errors.Is(err, logstore.ErrAssessmentPageFull) {
			// Only a failed read needs a count. All remaining retries fit
			// in the next prefix, and a single source can already truncate.
			if next := len(ips) / 2; counts == nil && next > 1 {
				counts, err = logs.AssessmentRequestCounts(ctx, ips[:next], high, since)
				if err != nil {
					return nil, 0, err
				}
			}
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		rows, err := scoreRequestsAt(ctx, requests, since.Add(reviewWindow).UnixMicro())
		for i := range rows {
			rows[i].WindowTruncated = truncated
		}
		return rows, len(ips), err
	}
	return nil, 0, nil
}

// Review ranks observed activity, never a calibrated probability.
type Review struct {
	IP              string       `json:"remote_addr"`
	Score           int          `json:"score"`
	Episodes        int          `json:"episodes"`
	Eligible        int          `json:"eligible"`
	Observed        int          `json:"observed"`
	WindowTruncated bool         `json:"window_truncated,omitempty"`
	MixedTraffic    bool         `json:"mixed_traffic,omitempty"`
	Signals         []RiskSignal `json:"signals,omitempty"`
	ModelVersion    string       `json:"model_version"`
	AssessedAt      time.Time    `json:"assessed_at"`
	LastHit         *time.Time   `json:"last_hit,omitempty"`
}

func reviewAt(r store.AssessmentRow, asOfUs int64) Review {
	const maxScore = 100
	v := Review{
		IP:              r.RemoteAddr,
		Score:           min(maxScore, max(0, r.Score)),
		Episodes:        r.Episodes,
		Eligible:        r.Eligible,
		Observed:        r.Observed,
		WindowTruncated: r.WindowTruncated,
		MixedTraffic:    r.MixedTraffic,
		ModelVersion:    r.ModelVersion,
		AssessedAt:      time.UnixMicro(r.AssessedUs).UTC(),
	}
	applyStoredSignals(&v, r.ModelVersion, r.SignalsJSON, asOfUs)
	if r.LastHitUs > 0 {
		at := time.UnixMicro(r.LastHitUs).UTC()
		v.LastHit = &at
	}
	return v
}

func applyStoredSignals(v *Review, modelVersion, signalsJSON string, asOfUs int64) {
	if signalsJSON == "" || signalsJSON == "[]" {
		return
	}
	var sigs []storedSignal
	if err := json.Unmarshal([]byte(signalsJSON), &sigs); err != nil || len(sigs) == 0 {
		return
	}
	// Earlier models only saved rounded points. Preserve those snapshots.
	project := modelVersion == ThreatModelVersion && asOfUs > 0 && len(sigs) <= len(categories)
	for _, s := range sigs {
		if s.LastSeen == nil || s.Strength <= 0 || categories[s.Category].halfLifeHours == 0 {
			project = false
			break
		}
	}
	if project {
		v.Score = scoreAt(sigs, asOfUs)
		v.MixedTraffic = v.MixedTraffic && v.Score > 0
	}
	v.Signals = make([]RiskSignal, len(sigs))
	for i, s := range sigs {
		v.Signals[i] = s.RiskSignal
	}
}

// ReadReviews loads one authorized page as of the provided cutoff.
func ReadReviews(ctx context.Context, ips []netip.Addr, asOf time.Time) (map[netip.Addr]Review, error) {
	keys := make([]string, len(ips))
	for i, ip := range ips {
		keys[i] = ip.Unmap().String()
	}
	rows, err := store.Assessments(ctx, keys, asOf.UnixMicro())
	if err != nil {
		return nil, err
	}
	out := make(map[netip.Addr]Review, len(rows))
	for _, r := range rows {
		if ip, err := netip.ParseAddr(r.RemoteAddr); err == nil {
			out[ip] = reviewAt(r, asOf.UnixMicro())
		}
	}
	return out, nil
}

// ListScoredReviewsAbove returns the latest retained IP profile reviews whose
// score is strictly above threshold as of asOf.
func ListScoredReviewsAbove(ctx context.Context, threshold int, asOf time.Time) ([]Review, error) {
	const maxScore = 100
	if threshold >= maxScore {
		return []Review{}, nil
	}
	cutoff := asOf.UTC()
	rows, err := store.LatestAssessmentsAbove(ctx, threshold, cutoff.Add(-reviewWindow).UnixMicro(), cutoff.UnixMicro())
	if err != nil {
		return nil, err
	}
	out := make([]Review, 0, len(rows))
	for _, r := range rows {
		v := reviewAt(r, cutoff.UnixMicro())
		if v.Score > threshold {
			out = append(out, v)
		}
	}
	return out, nil
}

// AnalysisProgress reports the current or most recently completed sweep.
type AnalysisProgress struct {
	Replaying  bool       `json:"replaying"`
	ReplayAt   *time.Time `json:"replay_at,omitempty"`
	Paused     bool       `json:"paused"`
	Processing bool       `json:"processing"`
	Processed  int64      `json:"processed"`
	Total      int64      `json:"total"`
	Active     bool       `json:"-"`
	ElapsedUs  int64      `json:"-"`
	Failed     bool       `json:"-"`
	Findings   []Review   `json:"findings"`
}

// ReadProgress retrieves the checkpoint and ten most recent affected sources.
func ReadProgress(ctx context.Context) (AnalysisProgress, error) {
	p, err := store.LoadProgress(ctx)
	if err != nil {
		return AnalysisProgress{}, err
	}
	rows, err := store.LatestFindings(ctx, time.Now().Add(-reviewWindow).UnixMicro())
	nowUs := time.Now().UTC().UnixMicro()
	v := AnalysisProgress{
		Replaying:  p.Replaying,
		Paused:     p.Paused,
		Processing: p.ThroughID != 0,
		Processed:  p.Processed,
		Total:      p.Total,
		Active:     p.LeaseToken != "" && p.LeaseUntilUs > nowUs,
		ElapsedUs:  p.ElapsedUs,
		Failed:     p.LastError != "",
		Findings:   make([]Review, 0, len(rows)),
	}
	if p.ReplayUs > 0 {
		at := time.UnixMicro(p.ReplayUs).UTC()
		v.ReplayAt = &at
	}
	for _, r := range rows {
		if finding := reviewAt(r, nowUs); finding.Score > 0 {
			v.Findings = append(v.Findings, finding)
		}
	}
	return v, err
}

// AssessmentPoint counts IPs with stored scores, not every input a worker visited.
// A nil count marks a bucket without retained observations.
type AssessmentPoint struct {
	At  time.Time `json:"at"`
	IPs *int64    `json:"ips"`
}

// AssessmentTrend returns bucketed distinct IP counts across a supported window (1, 6, or 24 hours).
func AssessmentTrend(ctx context.Context, hours int, now time.Time) ([]AssessmentPoint, error) {
	var step time.Duration
	switch hours {
	case 1:
		step = time.Minute
	case 6:
		step = 5 * time.Minute
	case 24:
		step = 30 * time.Minute
	default:
		return nil, errors.New("unsupported assessment trend window")
	}
	until := now.UTC().Truncate(time.Minute)
	from := until.Add(-time.Duration(hours) * time.Hour)
	rows, err := store.AssessmentBuckets(ctx, from.UnixMicro(), until.UnixMicro(), step.Microseconds())
	if err != nil {
		return nil, err
	}
	points := make([]AssessmentPoint, int(until.Sub(from)/step))
	for i := range points {
		points[i].At = from.Add(time.Duration(i) * step)
	}
	for _, r := range rows {
		points[r.Slot].IPs = &r.IPs
	}
	return points, nil
}
