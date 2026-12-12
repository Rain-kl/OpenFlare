// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
)

// MaxRepairSnapshotBytes bounds the input file before decoding. The Edge
// retains one frozen heartbeat, not an arbitrary history of its spool.
const MaxRepairSnapshotBytes = 8 << 20

type frozenGroup struct {
	BatchID  string `json:"batch_id"`
	IssuedAt int64  `json:"issued_at"`
	Entries  []struct {
		Log json.RawMessage `json:"log"`
	} `json:"entries"`
}

// Match Edge ReportedBatch serialization, retaining the exact original JSON
// inside each log (including escapes, unknown fields, and field ordering).
// Spool entry IDs are local u128 keys; none are included on the wire.
func frozenAccessBatch(snapshot []byte, batchID string) (protocol.AccessLogBatch, error) {
	var batch protocol.AccessLogBatch
	var groups []frozenGroup
	if len(snapshot) > MaxRepairSnapshotBytes || !protocol.ValidLogID(batchID) || json.Unmarshal(snapshot, &groups) != nil || len(groups) > maxHeartbeatBatches {
		return batch, logstore.ErrDeliveryConflict
	}
	total := 0
	for i := range groups {
		g := &groups[i]
		total += len(g.Entries)
		if total > maxHeartbeatItems || len(g.Entries) == 0 || len(g.Entries) > logstore.MaxAccessBatchItems {
			return batch, logstore.ErrDeliveryConflict
		}
		if g.BatchID != batchID {
			continue
		}
		if batch.BatchID != "" || g.IssuedAt <= 0 {
			return batch, logstore.ErrDeliveryConflict
		}
		var out bytes.Buffer
		out.WriteString(`{"batch_id":"` + batchID + `","issued_at":` + strconv.FormatInt(g.IssuedAt, 10) + `,"logs":[`)
		for j, entry := range g.Entries {
			if len(entry.Log) == 0 || entry.Log[0] != '{' {
				return batch, logstore.ErrDeliveryConflict
			}
			if j > 0 {
				out.WriteByte(',')
			}
			out.Write(entry.Log)
		}
		out.WriteString("]}")
		if json.Unmarshal(out.Bytes(), &batch) != nil {
			return batch, logstore.ErrDeliveryConflict
		}
	}
	if batch.BatchID == "" {
		return batch, logstore.ErrDeliveryConflict
	}
	return batch, nil
}

// RepairAccessBatch is a local maintenance operation; it never accepts an
// upload or trusts a supplied digest. The authenticated receipt is required
// before enriching anything from a file; no passive samples are emitted.
func RepairAccessBatch(ctx context.Context, nodeID, batchID string, snapshot []byte, confirmation string) (logstore.AccessRepair, error) {
	var empty logstore.AccessRepair
	batch, err := frozenAccessBatch(snapshot, batchID)
	if err != nil {
		return empty, err
	}
	ctx = db.WithPrimaryReads(ctx)
	d := logstore.AccessDelivery{NodeID: nodeID, BatchID: batchID, Digest: batch.Digest, IssuedAt: batch.IssuedAt, ItemCount: len(batch.Logs)}
	_, err = logstore.AccessDeliveryCommitted(ctx, d)
	if !errors.Is(err, logstore.ErrRequestCommitUnknown) {
		return empty, logstore.ErrDeliveryConflict
	}
	node, err := cpnode.GetNodeByNodeID(ctx, nodeID)
	if err != nil || node == nil || node.NodeType != nodeTypeEdge || node.Engine != enginePingora || node.IsQuarantined() {
		return empty, logstore.ErrDeliveryUnavailable
	}
	for i := range batch.Logs {
		if accessLogTime(&batch.Logs[i], time.Time{}).IsZero() {
			return empty, logstore.ErrDeliveryConflict
		}
	}
	rows, err := buildAccessRecords(ctx, nodeID, batch.Logs, nil, time.Time{}, requestSiteScope(ctx, node), settings.IsNetworkQualityEnabled(ctx), verifySummary)
	if err != nil {
		return empty, err
	}
	return logstore.RepairAccessDelivery(ctx, d, rows, sha256.Sum256(snapshot), confirmation)
}
