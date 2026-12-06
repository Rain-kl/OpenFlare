// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package worker

import (
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/stretchr/testify/assert"
)

func TestBuildQueuesFromConfig(t *testing.T) {
	prev := config.Config.Worker.Queues
	t.Cleanup(func() { config.Config.Worker.Queues = prev })

	config.Config.Worker.Queues = nil
	assert.Equal(t, map[string]int{task.QueueDefault: 1}, buildQueuesFromConfig())

	config.Config.Worker.Queues = []config.QueueConfig{
		{Name: "critical", Priority: 6},
		{Name: "default", Priority: 3},
		{Name: "", Priority: 5},
		{Name: "ignored_zero", Priority: 0},
	}
	assert.Equal(t, map[string]int{"critical": 6, "default": 3}, buildQueuesFromConfig())
}
