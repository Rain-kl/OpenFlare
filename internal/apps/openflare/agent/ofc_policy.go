// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package agent

import (
	"context"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

type ofcPolicyKey struct{}

func withOFCPolicy(ctx context.Context, node *model.OpenFlareNode) context.Context {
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
