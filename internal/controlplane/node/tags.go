// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package node

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/model"
)

// TagBindingSpec defines a desired tag binding for a node.
type TagBindingSpec = store.TagBindingSpec

var (
	// ErrUnknownNodeTag indicates a tag outside the node's own catalog.
	ErrUnknownNodeTag = store.ErrUnknownNodeTag
	// ErrMultipleNodeRegions indicates overlapping execution regions on a Compute node.
	ErrMultipleNodeRegions = store.ErrMultipleNodeRegions
	// ErrNodeRegionInUse indicates that removing a region would invalidate a configured resource.
	ErrNodeRegionInUse = store.ErrNodeRegionInUse
)

func toStoreTagSpecs(specs []TagBindingSpec) []store.TagBindingSpec {
	return specs
}

// ListTags returns all routing tags owned by ownerID, optionally filtered by kind.
func ListTags(ctx context.Context, ownerID uint64, kind string) ([]model.OpenFlareNodeTag, error) {
	return store.ListTags(ctx, ownerID, kind)
}

// GetTagByID returns an owner-scoped node tag by primary key.
func GetTagByID(ctx context.Context, ownerID uint64, id uint) (*model.OpenFlareNodeTag, error) {
	return store.GetTagByID(ctx, ownerID, id)
}

// CreateTag creates a new node tag.
func CreateTag(ctx context.Context, tag *model.OpenFlareNodeTag) error {
	return store.CreateTag(ctx, tag)
}

// SaveTag persists edits to an existing node tag.
func SaveTag(ctx context.Context, tag *model.OpenFlareNodeTag) error {
	return store.SaveTag(ctx, tag)
}

// DeleteTag removes a node tag and its node bindings atomically.
func DeleteTag(ctx context.Context, ownerID uint64, id uint) error {
	return store.DeleteTag(ctx, ownerID, id)
}

// DeleteTagBindings removes all tag bindings associated with nodeID.
func DeleteTagBindings(ctx context.Context, nodeID string) error {
	return store.DeleteTagBindings(ctx, nodeID)
}

// ListTagSummariesByNodeIDs returns resolved tag summaries grouped by node ID.
func ListTagSummariesByNodeIDs(ctx context.Context, nodeIDs []string) (map[string][]model.NodeTagSummary, error) {
	return store.ListTagSummariesByNodeIDs(ctx, nodeIDs)
}
