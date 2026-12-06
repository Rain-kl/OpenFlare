// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package nodeops

import (
	"context"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/stretchr/testify/require"
)

func TestPingTaskLifecycleAndNodeAttachment(t *testing.T) {
	testdb.OpenMigratedSQLite(t)
	ctx := context.Background()

	task1 := &OpenFlarePingTask{
		Name:      "Edge TCP",
		Clients:   StringSliceJSON{"edge-1"},
		DefaultOn: true,
		Type:      "tcp",
		Target:    "1.1.1.1:443",
		Interval:  60,
	}
	task2 := &OpenFlarePingTask{
		Name:      "Edge ICMP",
		Clients:   StringSliceJSON{},
		DefaultOn: false,
		Type:      "icmp",
		Target:    "8.8.8.8",
		Interval:  60,
	}
	require.NoError(t, CreateOpenFlarePingTask(ctx, task1))
	require.NoError(t, CreateOpenFlarePingTask(ctx, task2))
	require.Equal(t, int(task1.ID), task1.Weight)

	require.NoError(t, AttachNodeToDefaultOnPingTasks(ctx, "edge-2"))
	got1, err := GetOpenFlarePingTaskByID(ctx, task1.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"edge-1", "edge-2"}, []string(got1.Clients))

	got2, err := GetOpenFlarePingTaskByID(ctx, task2.ID)
	require.NoError(t, err)
	require.Empty(t, got2.Clients)

	require.Error(t, ReorderOpenFlarePingTasks(ctx, map[uint]int{999999: 1}))
	require.NoError(t, ReorderOpenFlarePingTasks(ctx, map[uint]int{task1.ID: 20, task2.ID: 10}))

	tasks, err := ListOpenFlarePingTasks(ctx)
	require.NoError(t, err)
	require.Len(t, tasks, 2)
	require.Equal(t, task2.ID, tasks[0].ID)

	require.NoError(t, RemoveNodeFromAllPingTasks(ctx, "edge-2"))
	got1, err = GetOpenFlarePingTaskByID(ctx, task1.ID)
	require.NoError(t, err)
	require.Equal(t, StringSliceJSON{"edge-1"}, got1.Clients)
}
