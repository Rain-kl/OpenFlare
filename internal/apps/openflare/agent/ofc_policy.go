// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

type ofcPolicyKey struct{}

func withOFCPolicy(ctx context.Context, node *cpnode.OpenFlareNode) context.Context {
	if _, loaded := ctx.Value(ofcPolicyKey{}).(cpnode.OFCPolicy); loaded || node.OFCPeerPort == 0 || !ofcEligible(node) {
		return ctx
	}
	policy, err := cpnode.GetOFCPolicy(ctx)
	if err != nil {
		logger.WarnF(ctx, "load OFC policy: %v", err)
	}
	return context.WithValue(ctx, ofcPolicyKey{}, policy)
}

func ofcPolicy(ctx context.Context) cpnode.OFCPolicy {
	policy, _ := ctx.Value(ofcPolicyKey{}).(cpnode.OFCPolicy)
	return policy
}
