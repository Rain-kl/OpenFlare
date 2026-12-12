// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"net/netip"
	"strings"
	"sync/atomic"

	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
)

// RequestSignal is a value projection, never a reference to a request, its
// audit JSON, or an optional attachment. Rule facts refer to the primary
// decision only; an observation elsewhere in the graph did not cause a block.
type RequestSignal struct {
	NodeID          string
	Host            string
	SiteRouteID     uint64
	IP              netip.Addr
	RequestID       string
	StartedAtUnixUs int64
	StatusCode      int32
	AttackRule      bool
}

// RequestSignals is a lossy, single-consumer tap on first committed writes.
// The writer outlives individual consumers; the channel is never closed.
type RequestSignals struct {
	input   chan RequestSignal
	dropped atomic.Uint64
	paused  atomic.Bool
}

// NewRequestSignals sets the maximum number of queued request summaries.
func NewRequestSignals(size int) *RequestSignals {
	return &RequestSignals{input: make(chan RequestSignal, size)}
}

// Input exposes only the receiving side to the detector.
func (q *RequestSignals) Input() <-chan RequestSignal { return q.input }

// Dropped counts signals missed due to a full queue, not failed log writes.
func (q *RequestSignals) Dropped() uint64 { return q.dropped.Load() }

// Pause stops accepting live summaries while the detector is disabled.
func (q *RequestSignals) Pause(paused bool) { q.paused.Store(paused) }

func (q *RequestSignals) offer(rows []m.NodeAccessLog) {
	if q == nil || q.paused.Load() {
		return
	}
	for i := range rows {
		s, ok := ProjectRequest(&rows[i])
		if !ok {
			continue
		}
		select {
		case q.input <- s:
		default:
			q.dropped.Add(1)
		}
	}
}

// ProjectRequest applies the same identity and evidence checks to live and stored requests.
func ProjectRequest(r *m.NodeAccessLog) (RequestSignal, bool) {
	const maxHostLen, maxNodeLen = 253, 64
	if r.NodeID == "" || len(r.NodeID) > maxNodeLen {
		return RequestSignal{}, false
	}
	host := strings.ToLower(strings.TrimSuffix(r.Host, "."))
	if host == "" || len(host) > maxHostLen || r.SiteRouteID == 0 || r.SiteReleaseSequence <= 0 || !deliveryDigest.MatchString(r.SitePayloadChecksum) ||
		r.StartedAtUnixUs <= 0 || r.StartedAtUnixUs > r.LoggedAt.UnixMicro() ||
		!deliveryID.MatchString(r.RequestID) || r.RequestID == "00000000000000000000000000000000" ||
		(r.ClientIPSource != "peer" && r.ClientIPSource != "trusted_proxy") {
		return RequestSignal{}, false
	}
	ip, err := netip.ParseAddr(r.RemoteAddr)
	if err != nil || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return RequestSignal{}, false
	}
	return RequestSignal{
		NodeID: r.NodeID, Host: host, SiteRouteID: r.SiteRouteID, IP: ip.Unmap(), RequestID: r.RequestID,
		StartedAtUnixUs: r.StartedAtUnixUs, StatusCode: r.StatusCode, AttackRule: primaryAttackRule(r),
	}, true
}

func primaryAttackRule(r *m.NodeAccessLog) bool {
	const blocked = "blocked"
	if r.WAFAction != blocked || r.DetectionsTruncated != 0 || len(r.SecurityEvents) == 0 || int(r.DetectionCount) != len(r.SecurityEvents) {
		return false
	}
	e := r.SecurityEvents[0]
	return e.Reason == "attack_protection" && e.RuleID != nil && *e.RuleID != 0 &&
		(e.RuleLevel == "hard_block" || e.RuleLevel == "enabled")
}
