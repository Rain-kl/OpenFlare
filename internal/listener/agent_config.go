// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package listener

import "context"

// AgentConfigChanged signals that edge or compute configuration changed and nodes should sync.
type AgentConfigChanged struct{}

var agentConfigChangedDispatcher eventDispatcher[AgentConfigChanged]

// OnAgentConfigChanged registers a subscriber notified after configuration changes commit.
func OnAgentConfigChanged(handler func(context.Context, AgentConfigChanged)) {
	agentConfigChangedDispatcher.subscribe(handler)
}

// EmitAgentConfigChanged notifies registered transports that configuration has changed.
func EmitAgentConfigChanged(ctx context.Context, event AgentConfigChanged) {
	agentConfigChangedDispatcher.emit(ctx, event)
}
