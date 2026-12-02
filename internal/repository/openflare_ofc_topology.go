// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/redis/go-redis/v9"
)

const (
	ofcTopologyPrefix = "ofc:topology:v1:"
	ofcGraphColumns   = ofcEndpointColumns + ", owner_user_id, network_group, ofc_peer_links_json, ofc_peer_links_at, capabilities_json"
)

// OpenFlareOFCTopology reads the shared plan for a single network group.
func OpenFlareOFCTopology(ctx context.Context, group string) (string, error) {
	if db.Redis == nil {
		return "", nil
	}
	return readOFCTopology(ctx, db.Redis, db.PrefixedKey(ofcTopologyPrefix+group))
}

// RefreshOpenFlareOFCTopology rate limits planning across controller processes.
// WATCH prevents a slow planner overwriting a newer plan if its lock expires.
func RefreshOpenFlareOFCTopology(ctx context.Context, group string, interval time.Duration, update func(string) (string, error)) error {
	if db.Redis == nil {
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

// ListOpenFlareOFCTopologyMembers reads one bounded planning snapshot.
func ListOpenFlareOFCTopologyMembers(ctx context.Context, scope model.OFCScope, since time.Time, limit int) ([]model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var nodes []model.OpenFlareNode
	err := liveOFCMembers(conn, scope, since).
		Select(ofcGraphColumns + ", asn").
		Order("node_id ASC").Limit(limit).Find(&nodes).Error
	return nodes, err
}

// ListOpenFlareOFCTopologyParticipants revalidates an assignment before it is sent.
func ListOpenFlareOFCTopologyParticipants(ctx context.Context, scope model.OFCScope, since time.Time, ids []string) ([]model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var nodes []model.OpenFlareNode
	err := liveOFCMembers(conn, scope, since).Select(ofcGraphColumns).
		Where("node_id IN ?", ids).Find(&nodes).Error
	return nodes, err
}

// ListOpenFlareOFCBackboneEndpoints loads only configured identifiers, across network groups.
func ListOpenFlareOFCBackboneEndpoints(ctx context.Context, since time.Time, ids []string) ([]model.OpenFlareNode, error) {
	conn := db.DB(ctx)
	if conn == nil {
		return nil, errors.New(errDatabaseNotInitialized)
	}
	var nodes []model.OpenFlareNode
	err := conn.Model(&model.OpenFlareNode{}).Select(ofcGraphColumns+", node_type, engine").
		Where("owner_user_id = 0 AND node_id IN ? AND last_seen_at >= ? AND ofc_peer_port > 0 AND quarantined_at IS NULL", ids, since).
		Find(&nodes).Error
	return nodes, err
}
