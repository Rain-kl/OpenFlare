// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package security

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// ErrAttackGroupReferenced indicates deletion would leave a dangling WAF reference.
var ErrAttackGroupReferenced = store.ErrAttackGroupReferenced

// DeleteAttackGroup checks all flows while holding the same group lock as graph writes.
func DeleteAttackGroup(ctx context.Context, id uint, referenced func(string) (bool, error)) error {
	return store.DeleteAttackGroup(ctx, id, referenced)
}

// ListAttackGroups returns all groups or only the supplied IDs.
func ListAttackGroups(ctx context.Context, ids []uint) ([]model.OpenFlareAttackGroup, error) {
	return store.ListAttackGroups(ctx, ids)
}

// SaveAttackGroup creates a group or updates one at group.ID.
func SaveAttackGroup(ctx context.Context, group *model.OpenFlareAttackGroup) error {
	return store.SaveAttackGroup(ctx, group)
}
