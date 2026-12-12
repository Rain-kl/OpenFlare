// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package exec

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/redis/go-redis/v9/maintnotifications"
	"gorm.io/gorm"
)

func setupExecTestEnv(t *testing.T) (context.Context, *miniredis.Miniredis) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "exec.db")
	conn, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := conn.AutoMigrate(&fixtures.OpenFlareNode{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}

	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis.Run: %v", err)
	}
	redisClient := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
		MaintNotificationsConfig: &maintnotifications.Config{
			Mode: maintnotifications.ModeDisabled,
		},
	})

	prevRedis := db.Redis
	db.SetDB(conn)
	db.Redis = redisClient
	t.Cleanup(func() {
		db.SetDB(nil)
		db.Redis = prevRedis
		_ = redisClient.Close()
		mr.Close()
	})
	return context.Background(), mr
}

func TestExecRunRecordAndList(t *testing.T) {
	ctx, _ := setupExecTestEnv(t)

	offlineNode := &fixtures.OpenFlareNode{
		NodeID:      "node-offline",
		Name:        "Offline Node",
		AccessToken: "tok-offline",
		NodeType:    "edge_node",
	}
	if err := db.DB(ctx).Create(offlineNode).Error; err != nil {
		t.Fatalf("create node: %v", err)
	}

	input := RunInput{
		Command: "uname -a",
		Clients: []string{"node-offline"},
	}
	prevWebShell := config.Config.EnableWebShell
	prevDemo := config.Config.DemoMode
	t.Cleanup(func() {
		config.Config.EnableWebShell = prevWebShell
		config.Config.DemoMode = prevDemo
	})

	config.Config.DemoMode = false
	config.Config.EnableWebShell = false
	if resp, err := RunCommand(ctx, 42, input); resp != nil || !errors.Is(err, ErrWebShellDisabled) {
		t.Fatalf("expected disabled execution, got response=%+v err=%v", resp, err)
	}

	config.Config.EnableWebShell = true
	resp, err := RunCommand(ctx, 42, input)
	if err != nil {
		t.Fatalf("RunCommand: %v", err)
	}
	if len(resp.OfflineClients) != 1 || len(resp.Results) != 1 || resp.Results[0].ExitCode == nil || *resp.Results[0].ExitCode != -1 {
		t.Fatalf("expected offline node marked with exit_code -1, got %+v", resp)
	}

	// A restart with WebShell disabled still allows outstanding results and history.
	config.Config.EnableWebShell = false
	if err := RecordResult(ctx, "node-offline", protocol.RemoteExecResultPayload{
		TaskID:     resp.TaskID,
		Result:     "Linux test 6.8.0\n",
		ExitCode:   0,
		FinishedAt: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatalf("RecordResult: %v", err)
	}

	task, err := GetTask(ctx, resp.TaskID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if len(task.Results) != 1 || task.Results[0].NodeName != "Offline Node" || task.Results[0].ExitCode == nil || *task.Results[0].ExitCode != 0 {
		t.Fatalf("unexpected task view: %+v", task)
	}

	list, err := ListTasks(ctx, 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListTasks: len=%d err=%v", len(list), err)
	}

	if err := DeleteTask(ctx, resp.TaskID); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	if _, err := GetTask(ctx, resp.TaskID); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("expected ErrTaskNotFound after delete, got %v", err)
	}
	if err := DeleteTask(ctx, resp.TaskID); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("expected ErrTaskNotFound on duplicate delete, got %v", err)
	}
}

func TestExecHistoryCapsAt20AndEvictsOldest(t *testing.T) {
	ctx, mr := setupExecTestEnv(t)

	if err := db.DB(ctx).Create(&fixtures.OpenFlareNode{
		NodeID:      "node-1",
		Name:        "Node 1",
		AccessToken: "tok-1",
		NodeType:    "edge_node",
	}).Error; err != nil {
		t.Fatalf("create node: %v", err)
	}

	prevWebShell := config.Config.EnableWebShell
	prevDemo := config.Config.DemoMode
	config.Config.EnableWebShell = true
	config.Config.DemoMode = false
	t.Cleanup(func() {
		config.Config.EnableWebShell = prevWebShell
		config.Config.DemoMode = prevDemo
	})

	createdIDs := make([]string, 0, 25)
	for i := 1; i <= 25; i++ {
		resp, err := RunCommand(ctx, 1, RunInput{
			Command: fmt.Sprintf("echo cmd-%02d", i),
			Clients: []string{"node-1"},
		})
		if err != nil {
			t.Fatalf("RunCommand[%d]: %v", i, err)
		}
		createdIDs = append(createdIDs, resp.TaskID)
	}

	list, err := ListTasks(ctx, 50)
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(list) != maxExecHistoryCount {
		t.Fatalf("ListTasks(50) len = %d, want %d", len(list), maxExecHistoryCount)
	}
	if list[0].Command != "echo cmd-25" {
		t.Fatalf("newest task command = %q, want %q", list[0].Command, "echo cmd-25")
	}
	if list[len(list)-1].Command != "echo cmd-06" {
		t.Fatalf("oldest retained task command = %q, want %q", list[len(list)-1].Command, "echo cmd-06")
	}

	// Evicted oldest 5 tasks must have both metadata and result keys deleted from Redis.
	for _, evictedID := range createdIDs[:5] {
		if _, err := GetTask(ctx, evictedID); !errors.Is(err, ErrTaskNotFound) {
			t.Fatalf("expected evicted task %s to return ErrTaskNotFound, got %v", evictedID, err)
		}
		if mr.Exists(execTaskKey(evictedID)) {
			t.Fatalf("evicted task key %s still exists in Redis", execTaskKey(evictedID))
		}
		if mr.Exists(execResultsKey(evictedID)) {
			t.Fatalf("evicted results key %s still exists in Redis", execResultsKey(evictedID))
		}
	}
}

func TestExecConcurrentResultRecording(t *testing.T) {
	ctx, _ := setupExecTestEnv(t)

	for _, nodeID := range []string{"node-a", "node-b", "node-c"} {
		if err := db.DB(ctx).Create(&fixtures.OpenFlareNode{
			NodeID:      nodeID,
			Name:        "Name " + nodeID,
			AccessToken: "tok-" + nodeID,
			NodeType:    "edge_node",
		}).Error; err != nil {
			t.Fatalf("create node %s: %v", nodeID, err)
		}
	}

	prevWebShell := config.Config.EnableWebShell
	prevDemo := config.Config.DemoMode
	config.Config.EnableWebShell = true
	config.Config.DemoMode = false
	t.Cleanup(func() {
		config.Config.EnableWebShell = prevWebShell
		config.Config.DemoMode = prevDemo
	})

	resp, err := RunCommand(ctx, 7, RunInput{
		Command: "id",
		Clients: []string{"node-a", "node-b", "node-c"},
	})
	if err != nil {
		t.Fatalf("RunCommand: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for idx, nodeID := range []string{"node-a", "node-b", "node-c"} {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			errs <- RecordResult(ctx, id, protocol.RemoteExecResultPayload{
				TaskID:     resp.TaskID,
				Result:     fmt.Sprintf("output-%s", id),
				ExitCode:   i,
				FinishedAt: time.Now().UTC().Format(time.RFC3339),
			})
		}(idx, nodeID)
	}
	wg.Wait()
	close(errs)
	for recErr := range errs {
		if recErr != nil {
			t.Fatalf("concurrent RecordResult error: %v", recErr)
		}
	}

	task, err := GetTask(ctx, resp.TaskID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if len(task.Results) != 3 {
		t.Fatalf("len(task.Results) = %d, want 3", len(task.Results))
	}
	for idx, nodeID := range []string{"node-a", "node-b", "node-c"} {
		got := task.Results[idx]
		if got.Client != nodeID || got.Result != "output-"+nodeID || got.ExitCode == nil || *got.ExitCode != idx {
			t.Fatalf("result[%d] = %+v, want client=%s output=%q exit=%d", idx, got, nodeID, "output-"+nodeID, idx)
		}
	}
}

func TestExecRequiresRedis(t *testing.T) {
	ctx, _ := setupExecTestEnv(t)
	db.Redis = nil

	if err := db.DB(ctx).Create(&fixtures.OpenFlareNode{
		NodeID:      "node-only",
		Name:        "Only",
		AccessToken: "tok-only",
		NodeType:    "edge_node",
	}).Error; err != nil {
		t.Fatalf("create node: %v", err)
	}

	prevWebShell := config.Config.EnableWebShell
	prevDemo := config.Config.DemoMode
	config.Config.EnableWebShell = true
	config.Config.DemoMode = false
	t.Cleanup(func() {
		config.Config.EnableWebShell = prevWebShell
		config.Config.DemoMode = prevDemo
	})

	if _, err := RunCommand(ctx, 1, RunInput{Command: "pwd", Clients: []string{"node-only"}}); !errors.Is(err, ErrStorageUnavailable) {
		t.Fatalf("RunCommand without Redis = %v, want ErrStorageUnavailable", err)
	}
	if _, err := ListTasks(ctx, 10); !errors.Is(err, ErrStorageUnavailable) {
		t.Fatalf("ListTasks without Redis = %v, want ErrStorageUnavailable", err)
	}
	if _, err := GetTask(ctx, "exec-1"); !errors.Is(err, ErrStorageUnavailable) {
		t.Fatalf("GetTask without Redis = %v, want ErrStorageUnavailable", err)
	}
	if err := DeleteTask(ctx, "exec-1"); !errors.Is(err, ErrStorageUnavailable) {
		t.Fatalf("DeleteTask without Redis = %v, want ErrStorageUnavailable", err)
	}
	if err := RecordResult(ctx, "node-only", protocol.RemoteExecResultPayload{TaskID: "exec-1", Result: "ok"}); !errors.Is(err, ErrStorageUnavailable) {
		t.Fatalf("RecordResult without Redis = %v, want ErrStorageUnavailable", err)
	}
}
