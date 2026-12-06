// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tunnel"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages"
	cpperf "github.com/Rain-kl/OpenFlare/internal/controlplane/performance"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/performance"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

const (
	snapshotKey            = "sites.v1"
	pagesDeliveryKey       = "pages-delivery.v1"
	performanceKey         = "performance.v1"
	tunnelRoutingKey       = "tunnel-routing.v1"
	tunnelIngressKey       = "tunnel-ingress.v1"
	ipGroupPrefix          = "waf.ip-group.v1/"
	maxInlineConfigBytes   = 8 << 10
	maxManifestInlineBytes = 32 << 10
)

var (
	errConfigResourceNotFound = errors.New("configuration resource not found")
	errConfigResourceChanged  = errors.New("configuration resource changed")
)

type configResource struct {
	protocol.ConfigResource
	pull func(context.Context) (string, error)
	body string
}

type configProvider struct {
	key      string
	prefix   bool
	describe func(context.Context, *cpnode.OpenFlareNode) (map[string]configResource, error)
}

// Providers own resource discovery and scoping. The transport applies the same
// inline limit, digest checks, and authorization rules to all resource types.
var configProviders = []configProvider{
	{key: performanceKey, describe: describePerformancePolicy},
	{key: snapshotKey, describe: describeSiteSnapshot},
	{key: pagesDeliveryKey, describe: describePagesDelivery},
	{key: tunnelRoutingKey, describe: describeTunnelRouting},
	{key: tunnelIngressKey, describe: describeTunnelIngress},
	{key: ofcNeighborsKey, describe: describeOFCNeighbors},
	{key: ofcTopologyKey, describe: describeOFCTopology},
	{key: ofcProbeKey, describe: describeOFCProbe},
	{key: ofcGraphKey, describe: describeOFCGraph},
	{key: ofcFillOwnersKey, describe: describeOFCFillOwners},
	{key: computeKey, describe: describeComputeAssignments},
	{key: ipGroupPrefix, prefix: true, describe: describeIPGroups},
}

func describeTunnelIngress(ctx context.Context, node *cpnode.OpenFlareNode) (map[string]configResource, error) {
	config, err := tunnel.DescribeEdgeTunnelIngress(ctx, node)
	if err != nil || config == nil {
		return nil, err
	}
	resource, err := inlineResource(config, "")
	return map[string]configResource{tunnelIngressKey: resource}, err
}

func configManifest(ctx context.Context, node *cpnode.OpenFlareNode, latestSiteRevision string) *protocol.ConfigManifest {
	ctx = db.WithPrimaryReads(ctx)
	ctx = withOFCSwapSnapshot(withOFCPolicy(ctx, node), node)
	manifest := &protocol.ConfigManifest{Version: protocol.EdgeConfigSyncVersion,
		PagesDeliverySupported: node.Engine == enginePingora && node.NodeType == nodeTypeEdge,
		Resources:              make(map[string]protocol.ConfigResource)}
	remaining := maxManifestInlineBytes
	for _, provider := range configProviders {
		resources, err := provider.describe(ctx, node)
		if err != nil {
			logger.ErrorF(ctx, "describe node %s configuration resource %s: %v", node.NodeID, provider.key, err)
			continue
		}
		for _, key := range slices.Sorted(maps.Keys(resources)) {
			resource := resources[key].ConfigResource
			if key == snapshotKey && latestSiteRevision != "" && resource.Revision == latestSiteRevision {
				resource.Metadata = nil
			}
			if len(resource.InlineJSON) > remaining {
				resource.InlineJSON = ""
			}
			remaining -= len(resource.InlineJSON)
			manifest.Resources[key] = resource
		}
	}
	return manifest
}

func pullConfigResource(ctx context.Context, node *cpnode.OpenFlareNode, key, digest string) (string, error) {
	ctx = db.WithPrimaryReads(ctx)
	for _, provider := range configProviders {
		if provider.key != key && (!provider.prefix || !strings.HasPrefix(key, provider.key)) {
			continue
		}
		if strings.HasPrefix(key, "ofc-") {
			ctx = withOFCSwapSnapshot(withOFCPolicy(ctx, node), node)
		}
		resources, err := provider.describe(ctx, node)
		if err != nil {
			return "", err
		}
		resource, exists := resources[key]
		if !exists {
			return "", errConfigResourceNotFound
		}
		if resource.SHA256 != digest {
			return "", errConfigResourceChanged
		}
		body := resource.body
		if resource.pull != nil {
			body, err = resource.pull(ctx)
			if err != nil {
				return "", err
			}
		}
		if resourceDigest(body) != digest {
			return "", errConfigResourceChanged
		}
		return body, nil
	}
	return "", errConfigResourceNotFound
}

func inlineResource(data any, revision string) (configResource, error) {
	encoded, err := json.Marshal(data)
	if err != nil {
		return configResource{}, err
	}
	body := string(encoded)
	ref := protocol.ConfigResource{SHA256: resourceDigest(body), Revision: revision}
	if len(body) <= maxInlineConfigBytes {
		ref.InlineJSON = body
	}
	return configResource{ConfigResource: ref, body: body}, nil
}

func resourceDigest(body string) string {
	digest := sha256.Sum256([]byte(body))
	return hex.EncodeToString(digest[:])
}

func describeSiteSnapshot(ctx context.Context, _ *cpnode.OpenFlareNode) (map[string]configResource, error) {
	meta, err := publication.ActiveSiteMetadata(ctx)
	if isActiveConfigNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return map[string]configResource{
		snapshotKey: {
			ConfigResource: protocol.ConfigResource{SHA256: meta.PayloadChecksum, Revision: meta.Version, Metadata: meta},
			pull: func(ctx context.Context) (string, error) {
				payload, err := publication.PullSitePayload(ctx, meta.ReleaseSequence)
				if errors.Is(err, publication.ErrSiteReleaseChanged) {
					return "", errConfigResourceChanged
				}
				return payload, err
			},
		},
	}, nil
}

func describePagesDelivery(ctx context.Context, node *cpnode.OpenFlareNode) (map[string]configResource, error) {
	if node.Engine != enginePingora || node.NodeType != nodeTypeEdge {
		return nil, nil
	}
	meta, err := publication.ActiveSiteMetadata(ctx)
	if isActiveConfigNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	projects, err := publication.PublishedPagesProjects(ctx, meta)
	if err != nil {
		return nil, err
	}
	catalog, err := pages.DescribePagesDelivery(ctx, node.OwnerUserID, meta.Version, slices.Sorted(maps.Keys(projects)))
	if err != nil {
		return nil, err
	}
	resource, err := inlineResource(catalog, meta.Version)
	// Send only the digest on heartbeats. The Edge fetches changed catalogs asynchronously.
	resource.InlineJSON = ""
	return map[string]configResource{pagesDeliveryKey: resource}, err
}

func describePerformancePolicy(ctx context.Context, node *cpnode.OpenFlareNode) (map[string]configResource, error) {
	var policy performance.NodePolicy
	encoded, err := cpperf.GetNodePolicy(ctx, node.NodeID)
	if err == nil {
		policy.Settings, err = performance.Decode(encoded)
	} else if errors.Is(err, gorm.ErrRecordNotFound) {
		err = nil
	}
	if err != nil {
		return nil, err
	}
	if node.NodeType == nodeTypeEdge && node.Engine == enginePingora {
		if policy.Settings == nil {
			policy.Settings, err = performance.Normalize(nil)
			if err != nil {
				return nil, err
			}
		}
		policy.Settings[performance.OFCPeerPortKey] = node.OFCPeerListenPort
		// Older Edge binaries require this field to deserialize performance.v1.
		const legacyDefaultCacheCapacityMiB = 128
		maxObjMiB, _ := policy.Settings["cache_max_object_mib"].(int)
		policy.Settings["cache_capacity_mib"] = max(legacyDefaultCacheCapacityMiB, maxObjMiB)
	}
	resource, err := inlineResource(policy, "")
	return map[string]configResource{performanceKey: resource}, err
}

func describeIPGroups(ctx context.Context, _ *cpnode.OpenFlareNode) (map[string]configResource, error) {
	groups, err := validatedAgentWAFIPGroups(ctx, nil, true, enginePingora)
	if err != nil {
		return nil, err
	}
	resources := make(map[string]configResource, len(groups))
	for _, group := range groups {
		resource, err := inlineResource(group, group.Checksum)
		if err != nil {
			return nil, err
		}
		resources[ipGroupPrefix+strconv.FormatUint(uint64(group.ID), 10)] = resource
	}
	return resources, nil
}

func describeTunnelRouting(ctx context.Context, node *cpnode.OpenFlareNode) (map[string]configResource, error) {
	snapshot, err := publication.BuildTunnelRoutingSnapshot(ctx, node.OwnerUserID, node.ID, node.HasCapability(protocol.TunnelIngressCapability))
	if err != nil {
		return nil, err
	}
	resource, err := inlineResource(snapshot, strconv.FormatInt(snapshot.GeneratedAtUnix, 10))
	if err != nil {
		return nil, err
	}
	return map[string]configResource{tunnelRoutingKey: resource}, nil
}
