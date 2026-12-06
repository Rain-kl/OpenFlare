// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	// OFCNeighborsPerSide is the degree allowance on each side of an ordered OFC member.
	OFCNeighborsPerSide = 2

	ofcEndpointColumns = "node_id, ip, ofc_peer_port, ofc_peer_certificate"
	ofcGraphColumns    = ofcEndpointColumns + ", owner_user_id, ofc_peer_links_json, ofc_peer_links_at, capabilities_json"
	ofcTopologyPrefix  = "ofc:topology:v1:"
	maxFillCandidates  = 16
	maxGraphHops       = 2
	maxCandidateHops   = 2
)

// ClaimOFCArchiveSeed grants one background seed attempt per group and immutable deployment.
func ClaimOFCArchiveSeed(ctx context.Context, group string, deploymentID uint, lifetime time.Duration) (bool, error) {
	if db.Redis == nil {
		return false, nil
	}
	key := db.PrefixedKey(fmt.Sprintf("ofc:archive_seed:%s:%d", group, deploymentID))
	return db.Redis.SetNX(ctx, key, "1", lifetime).Result()
}

// OFCTopology reads the shared OFC plan for an owner graph.
func OFCTopology(ctx context.Context, group string) (string, error) {
	if db.Redis == nil || group == "" {
		return "", nil
	}
	return readOFCTopology(ctx, db.Redis, db.PrefixedKey(ofcTopologyPrefix+group))
}

// RefreshOFCTopology rate-limits and atomically updates the OFC plan across controllers.
func RefreshOFCTopology(ctx context.Context, group string, interval time.Duration, update func(string) (string, error)) error {
	if db.Redis == nil || group == "" {
		return nil
	}
	key := db.PrefixedKey(ofcTopologyPrefix + group)
	acquired, err := db.Redis.SetNX(ctx, db.PrefixedKey("ofc:topology:tick:v1:"+group), "1", interval).Result()
	if err != nil || !acquired {
		return err
	}
	err = db.Redis.Watch(ctx, func(tx *redis.Tx) error {
		old, err := readOFCTopology(ctx, tx, key)
		if err != nil {
			return err
		}
		next, err := update(old)
		if err != nil || next == old {
			return err
		}
		_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
			pipe.Set(ctx, key, next, 0)
			return nil
		})
		return err
	}, key)
	if errors.Is(err, redis.TxFailedErr) {
		return nil
	}
	return err
}

func readOFCTopology(ctx context.Context, client redis.Cmdable, key string) (string, error) {
	raw, err := client.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	return raw, err
}

// ListOFCTopologyMembers reads one bounded planning snapshot for an OFC scope.
func ListOFCTopologyMembers(ctx context.Context, scope OFCScope, since time.Time, limit int) ([]OpenFlareNode, error) {
	if scope.OwnerUserID == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []openFlareNodeRow
	err := liveOFCMembers(conn, scope, since).
		Select(ofcGraphColumns + ", asn").
		Order("node_id ASC").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return openFlareNodesFromRows(rows), nil
}

// ListOFCTopologyParticipants revalidates requested OFC participants before delivery.
func ListOFCTopologyParticipants(ctx context.Context, scope OFCScope, since time.Time, ids []string) ([]OpenFlareNode, error) {
	if scope.OwnerUserID == 0 || len(ids) == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []openFlareNodeRow
	err := liveOFCMembers(conn, scope, since).Select(ofcGraphColumns).
		Where("node_id IN ?", ids).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return openFlareNodesFromRows(rows), nil
}

// ListOFCNeighbors returns the live members on either side of a node's ID.
func ListOFCNeighbors(ctx context.Context, node *OpenFlareNode, since time.Time) ([]OpenFlareNode, error) {
	return listOFCWindow(ctx, node, since, OFCNeighborsPerSide, ofcEndpointColumns)
}

// ListOFCGraphWindow includes nearest OFC members reachable within two hops.
func ListOFCGraphWindow(ctx context.Context, node *OpenFlareNode, since time.Time) ([]OpenFlareNode, error) {
	return listOFCWindow(ctx, node, since, maxGraphHops*OFCNeighborsPerSide, ofcGraphColumns)
}

// ListOFCGraphNeighbors includes link reports for a remote first-hop OFC neighbor.
func ListOFCGraphNeighbors(ctx context.Context, node *OpenFlareNode, since time.Time) ([]OpenFlareNode, error) {
	return listOFCWindow(ctx, node, since, OFCNeighborsPerSide, ofcGraphColumns)
}

// ListOFCThreeHopWindow bounds candidates for extended OFC graph construction.
func ListOFCThreeHopWindow(ctx context.Context, node *OpenFlareNode, since time.Time, radius int) ([]OpenFlareNode, error) {
	return listOFCWindow(ctx, node, since, radius, ofcGraphColumns)
}

// ListOFCProbeWindow includes each candidate and its own candidate window.
func ListOFCProbeWindow(ctx context.Context, node *OpenFlareNode, since time.Time, candidateRadius int) ([]OpenFlareNode, error) {
	return listOFCWindow(ctx, node, since, maxCandidateHops*candidateRadius, ofcEndpointColumns+", capabilities_json")
}

// ListOFCFillCandidates returns the bounded live fill-candidate list for an OFC scope.
func ListOFCFillCandidates(ctx context.Context, scope OFCScope, since time.Time) ([]OpenFlareNode, error) {
	if scope.OwnerUserID == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	var rows []openFlareNodeRow
	err := liveOFCMembers(conn, scope, since).Select("node_id", "ip").
		Order("node_id ASC").Limit(maxFillCandidates).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return openFlareNodesFromRows(rows), nil
}

func listOFCWindow(ctx context.Context, node *OpenFlareNode, since time.Time, perSide int, columns string) ([]OpenFlareNode, error) {
	if node == nil || node.OwnerUserID == 0 {
		return nil, nil
	}
	conn := db.DB(ctx)
	if conn == nil {
		return nil, db.ErrDatabaseNotInitialized
	}
	query := liveOFCMembers(conn, node.OFCScope(), since).Select(columns)
	var lower, upper []openFlareNodeRow
	if err := query.Session(&gorm.Session{}).Where("node_id < ?", node.NodeID).Order("node_id DESC").Limit(perSide).Find(&lower).Error; err != nil {
		return nil, err
	}
	if err := query.Session(&gorm.Session{}).Where("node_id > ?", node.NodeID).Order("node_id ASC").Limit(perSide).Find(&upper).Error; err != nil {
		return nil, err
	}
	return openFlareNodesFromRows(append(lower, upper...)), nil
}

func liveOFCMembers(conn *gorm.DB, scope OFCScope, since time.Time) *gorm.DB {
	if scope.OwnerUserID == 0 {
		return conn.Model(&openFlareNodeRow{}).Where("1 = 0")
	}
	return conn.Model(&openFlareNodeRow{}).
		Where("owner_user_id = ? AND ofc_peer_port > 0 AND node_type = 'edge_node' AND engine = 'pingora' AND quarantined_at IS NULL", scope.OwnerUserID).
		Where("last_seen_at >= ?", since.UTC())
}
