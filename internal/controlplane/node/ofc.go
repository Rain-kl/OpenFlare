// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node/internal/store"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

// GetOFCPolicy reads the OFC routing policy through the system configuration cache.
func GetOFCPolicy(ctx context.Context) (OFCPolicy, error) {
	var policy OFCPolicy
	config, err := settings.GetSystemConfigByKey(db.WithPrimaryReads(ctx), model.ConfigKeyOFCPolicy)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return policy, nil
	}
	if err != nil {
		return policy, err
	}
	if err := json.Unmarshal([]byte(config.Value), &policy); err != nil {
		return OFCPolicy{}, err
	}
	return policy, nil
}

// ListMeshNodes reads bounded live mesh members for an owner scope ordered by node_id.
func ListMeshNodes(ctx context.Context, scope OFCScope, since time.Time, limit int) ([]OpenFlareNode, error) {
	return store.ListMeshNodes(ctx, scope, since, limit)
}
