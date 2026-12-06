// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package observability owns telemetry ingestion, path observations, and aggregated query views.
package observability

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/observability/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// Compute path selection priorities, diagnostic codes, outcomes, and observation windows.
const (
	ComputePathKindLocalUnix   = "local_unix"
	ComputePathKindEdgeMesh    = "ofc"
	ComputePathKindEdgeIngress = "edge_ingress"

	ComputePathPriorityLocalUnix   = 1
	ComputePathPriorityEdgeIngress = 3
	ComputePathPriorityEdgeMesh    = 4
	computePathPriorityUnknown     = 99

	ComputeDiagnosticOK               = "ok"
	ComputeDiagnosticNoCandidatePaths = "no_candidate_paths"
	ComputeDiagnosticConnectionFailed = "connection_failed"
	ComputeDiagnosticAuthFailed       = "auth_failed"
	ComputeDiagnosticExecutorNotReady = "executor_not_ready"

	ComputeOutcomeConnected           = "connected"
	ComputeOutcomeRejected            = "rejected"
	ComputeOutcomeExecutorNotReady    = "executor_not_ready"
	ComputeOutcomeUpstreamUnavailable = "upstream_unavailable"
	ComputeOutcomeUnexpectedReply     = "unexpected_reply"
	ComputeOutcomeTimeout             = "timeout"
	ComputeOutcomeUnreachable         = "unreachable"
	ComputeOutcomeInvalidPath         = "invalid_path"
	ComputeOutcomeExpired             = "expired"

	ComputeObservationFreshWindow = 90 * time.Second
	ComputeObservationStaleWindow = 10 * time.Minute
)

// EdgeObservationNode identifies the Edge reporting path observations.
type EdgeObservationNode struct {
	ID          uint
	OwnerUserID uint64
}

// ComputePathObservation projects a persisted Edge-to-Compute path probe or call observation.
type ComputePathObservation struct {
	ID             uint      `json:"id"`
	EdgeNodeID     uint      `json:"edge_node_id"`
	ComputeNodeID  uint      `json:"compute_node_id"`
	PathKind       string    `json:"path_kind"`
	RelayID        uint      `json:"relay_id"`
	Source         string    `json:"source"`
	Outcome        string    `json:"outcome"`
	DiagnosticCode string    `json:"diagnostic_code"`
	RTTMs          float64   `json:"rtt_ms"`
	HTTPCode       int       `json:"http_code"`
	Detail         string    `json:"detail,omitempty"`
	ObservedAt     time.Time `json:"observed_at"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ComputePathPriority returns the canonical routing priority (smaller is higher priority).
func ComputePathPriority(kind string) int {
	switch strings.TrimSpace(kind) {
	case ComputePathKindLocalUnix:
		return ComputePathPriorityLocalUnix
	case ComputePathKindEdgeIngress:
		return ComputePathPriorityEdgeIngress
	case ComputePathKindEdgeMesh:
		return ComputePathPriorityEdgeMesh
	default:
		return computePathPriorityUnknown
	}
}

// ClassifyComputeDiagnosticCode maps a raw probe/call outcome and HTTP status to a canonical diagnostic code.
func ClassifyComputeDiagnosticCode(outcome string, httpCode int) string {
	switch strings.TrimSpace(outcome) {
	case ComputeOutcomeConnected:
		return ComputeDiagnosticOK
	case ComputeOutcomeRejected, ComputeOutcomeExpired:
		return ComputeDiagnosticAuthFailed
	case ComputeOutcomeExecutorNotReady:
		return ComputeDiagnosticExecutorNotReady
	case ComputeOutcomeUpstreamUnavailable:
		if httpCode == http.StatusServiceUnavailable {
			return ComputeDiagnosticExecutorNotReady
		}
		return ComputeDiagnosticConnectionFailed
	case ComputeOutcomeTimeout, ComputeOutcomeUnreachable, ComputeOutcomeInvalidPath, ComputeOutcomeUnexpectedReply:
		return ComputeDiagnosticConnectionFailed
	default:
		switch httpCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return ComputeDiagnosticAuthFailed
		case http.StatusServiceUnavailable:
			return ComputeDiagnosticExecutorNotReady
		default:
			return ComputeDiagnosticConnectionFailed
		}
	}
}

// PersistEdgeComputeObservations validates and upserts probe/call path observations reported by an Edge node.
func PersistEdgeComputeObservations(
	ctx context.Context,
	edge EdgeObservationNode,
	reports []protocol.ComputePathObservationReport,
	observedFallback time.Time,
) error {
	if edge.ID == 0 || len(reports) == 0 {
		return nil
	}
	if observedFallback.IsZero() {
		observedFallback = time.Now().UTC()
	}
	rows := make([]ComputePathObservation, 0, len(reports))
	for _, rep := range reports {
		if rep.ComputeNodeID == 0 || rep.ComputeNodeID == edge.ID {
			continue
		}
		kind := strings.TrimSpace(rep.PathKind)
		switch kind {
		case ComputePathKindLocalUnix, ComputePathKindEdgeIngress, ComputePathKindEdgeMesh:
		default:
			continue
		}
		source := strings.TrimSpace(rep.Source)
		if source != "call" {
			source = "probe"
		}
		outcome := strings.TrimSpace(rep.Outcome)
		if outcome == "" {
			outcome = ComputeOutcomeUnreachable
		}
		diag := strings.TrimSpace(rep.DiagnosticCode)
		if diag == "" {
			diag = ClassifyComputeDiagnosticCode(outcome, int(rep.HTTPCode))
		}
		obsTime := observedFallback
		if rep.ObservedAtUnix > 0 {
			obsTime = time.Unix(rep.ObservedAtUnix, 0).UTC()
		}
		rows = append(rows, ComputePathObservation{
			EdgeNodeID:     edge.ID,
			ComputeNodeID:  rep.ComputeNodeID,
			PathKind:       kind,
			Source:         source,
			Outcome:        outcome,
			DiagnosticCode: diag,
			RTTMs:          rep.RTTMs,
			HTTPCode:       int(rep.HTTPCode),
			Detail:         strings.TrimSpace(rep.Detail),
			ObservedAt:     obsTime,
		})
	}
	return UpsertComputePathObservations(ctx, rows)
}

// UpsertComputePathObservations persists latest Edge-to-Compute path observations.
func UpsertComputePathObservations(ctx context.Context, observations []ComputePathObservation) error {
	rows := make([]store.ComputePathObservationRow, len(observations))
	for i, obs := range observations {
		rows[i] = store.ComputePathObservationRow(obs)
	}
	return store.UpsertComputePathObservations(ctx, rows)
}

// ListComputePathObservations returns persisted Edge-to-Compute path observations newest first.
func ListComputePathObservations(ctx context.Context) ([]ComputePathObservation, error) {
	rows, err := store.ListComputePathObservations(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ComputePathObservation, len(rows))
	for i, row := range rows {
		out[i] = ComputePathObservation(row)
	}
	return out, nil
}
