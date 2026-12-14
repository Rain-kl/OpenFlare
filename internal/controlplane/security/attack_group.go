// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package security

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security/internal/store"
)

// DefaultAttackGroupBlockThreshold is the default cumulative raw evidence threshold before blocking.
const DefaultAttackGroupBlockThreshold = store.DefaultAttackGroupBlockThreshold

// AttackGroup contains default category levels, rule overrides, and block threshold.
type AttackGroup = store.AttackGroup // @name model.OpenFlareAttackGroup

// ErrAttackGroupReferenced indicates deletion would leave a dangling WAF reference.
var ErrAttackGroupReferenced = store.ErrAttackGroupReferenced

// DeleteAttackGroup checks all flows while holding the same group lock as graph writes.
func DeleteAttackGroup(ctx context.Context, id uint, referenced func(string) (bool, error)) error {
	return store.DeleteAttackGroup(ctx, id, referenced)
}

// ListAttackGroups returns all groups or only the supplied IDs.
func ListAttackGroups(ctx context.Context, ids []uint) ([]AttackGroup, error) {
	return store.ListAttackGroups(ctx, ids)
}

// SaveAttackGroup creates a group or updates one at group.ID.
func SaveAttackGroup(ctx context.Context, group *AttackGroup) error {
	return store.SaveAttackGroup(ctx, group)
}
