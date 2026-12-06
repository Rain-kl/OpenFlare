// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication/internal/store"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// ApplyLog stores node configuration apply results.
type ApplyLog struct {
	ID                  uint      `json:"id"`
	NodeID              string    `json:"node_id"`
	Version             string    `json:"version"`
	Result              string    `json:"result"`
	Message             string    `json:"message"`
	Checksum            string    `json:"checksum"`
	Engine              string    `json:"engine"`
	ReleaseSequence     int64     `json:"release_sequence"`
	PayloadChecksum     string    `json:"payload_checksum"`
	MainConfigChecksum  string    `json:"main_config_checksum"`
	RouteConfigChecksum string    `json:"route_config_checksum"`
	SupportFileCount    int       `json:"support_file_count"`
	CreatedAt           time.Time `json:"created_at"`
}

// RecordApplyLog persists an agent report and updates the eligible node summary atomically.
func RecordApplyLog(ctx context.Context, payload protocol.ApplyLogPayload, now time.Time) (*ApplyLog, error) {
	log := store.ApplyLogRow{
		NodeID: payload.NodeID, Version: payload.Version, Result: payload.Result, Message: payload.Message,
		Checksum: payload.Checksum, MainConfigChecksum: payload.MainConfigChecksum,
		RouteConfigChecksum: payload.RouteConfigChecksum, SupportFileCount: payload.SupportFileCount,
		Engine: payload.Engine, ReleaseSequence: payload.ReleaseSequence, PayloadChecksum: payload.PayloadChecksum,
		CreatedAt: now,
	}
	var notify func()
	err := db.WithinTx(ctx, func(txCtx context.Context) error {
		repeat, err := repeatLegacyApplyLog(txCtx, &log)
		if err != nil {
			return err
		}
		if !repeat {
			if err := store.CreateOpenFlareApplyLog(txCtx, &log); err != nil {
				return err
			}
		}
		if log.Engine == node.EnginePingora {
			active, err := store.MatchesActiveRelease(txCtx, log)
			if err != nil || !active {
				return err
			}
		}
		notify, err = node.RecordApplySummary(txCtx, payload.NodeID, payload.Result, payload.Version, payload.Message, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	if notify != nil {
		notify()
	}
	result := ApplyLog(log)
	return &result, nil
}

func repeatLegacyApplyLog(ctx context.Context, log *store.ApplyLogRow) (bool, error) {
	if log.Engine == node.EnginePingora || log.Result != "success" {
		return false, nil
	}
	latest, err := store.GetLatestOpenFlareApplyLogByNodeID(ctx, log.NodeID)
	if err != nil {
		return false, err
	}
	if latest == nil || latest.Result != "success" || !strings.EqualFold(strings.TrimSpace(latest.Engine), log.Engine) ||
		strings.TrimSpace(latest.Version) != log.Version || strings.TrimSpace(latest.Checksum) != log.Checksum {
		return false, nil
	}
	*log = *latest
	return true, nil
}

// ListApplyLogs loads a page and the number of matching application records.
func ListApplyLogs(ctx context.Context, nodeID string, page, size int) ([]*ApplyLog, int64, error) {
	logs, err := store.ListOpenFlareApplyLogs(ctx, store.ApplyLogQuery{NodeID: nodeID, PageNo: page, PageSize: size})
	if err != nil {
		return nil, 0, err
	}
	total, err := store.CountOpenFlareApplyLogs(ctx, nodeID)
	return convertApplyLogs(logs), total, err
}

func convertApplyLogs(logs []*store.ApplyLogRow) []*ApplyLog {
	out := make([]*ApplyLog, len(logs))
	for i, log := range logs {
		out[i] = (*ApplyLog)(log)
	}
	if logs == nil {
		return nil
	}
	return out
}

// LatestApplyLogs returns the latest application record for each requested node.
func LatestApplyLogs(ctx context.Context, nodeIDs []string) (map[string]*ApplyLog, error) {
	logs, err := store.GetLatestOpenFlareApplyLogsByNodeIDs(ctx, nodeIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*ApplyLog, len(logs))
	for id, log := range logs {
		out[id] = (*ApplyLog)(log)
	}
	return out, nil
}

// CleanupApplyLogs deletes records before cutoff or deletes all records when cutoff is nil.
func CleanupApplyLogs(ctx context.Context, cutoff *time.Time) (int64, error) {
	if cutoff == nil {
		return store.DeleteAllOpenFlareApplyLogs(ctx)
	}
	return store.DeleteOpenFlareApplyLogsBefore(ctx, *cutoff)
}
