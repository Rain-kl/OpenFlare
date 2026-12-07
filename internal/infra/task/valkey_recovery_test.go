// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package task

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/alicebob/miniredis/v2"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const fixtureRecoveryEvent = "./.openflare-quarantine.Abc123"

func installRecoveryBroker(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	broker := miniredis.RunT(t)
	previous := db.Redis
	previousConfig := config.Config.Redis
	config.Config.Redis.Addrs = []string{broker.Addr()}
	config.Config.Redis.ClusterMode = false
	config.Config.Redis.MasterName = ""
	config.Config.Redis.DB = 0
	client := redis.NewClient(&redis.Options{Addr: broker.Addr()})
	db.Redis = client
	t.Cleanup(func() {
		db.Redis = previous
		config.Config.Redis = previousConfig
		_ = client.Close()
	})
	return broker
}

func TestReconcileValkeyRecovery(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, database *gorm.DB) {
		installRecoveryBroker(t)
		ctx := context.Background()
		cases := []struct {
			id           string
			status, want model.TaskExecutionStatus
			queued       bool
		}{
			{"missing-pending", model.TaskExecutionStatusPending, model.TaskExecutionStatusFailed, false},
			{"missing-running", model.TaskExecutionStatusRunning, model.TaskExecutionStatusFailed, false},
			{"present-pending", model.TaskExecutionStatusPending, model.TaskExecutionStatusPending, true},
			{"already-succeeded", model.TaskExecutionStatusSucceeded, model.TaskExecutionStatusSucceeded, false},
		}
		client := asynq.NewClientFromRedisClient(db.Redis)
		for _, c := range cases {
			record := &model.TaskExecution{TaskID: c.id, TaskType: "test:recovery", Status: c.status, Retryable: true, Payload: "test-payload", Log: "durable-log"}
			if err := CreateTaskExecution(ctx, record); err != nil {
				t.Fatal(err)
			}
			if c.queued {
				if _, err := client.Enqueue(asynq.NewTask("test:recovery", nil), asynq.TaskID(c.id), asynq.Queue("recovery-test")); err != nil {
					t.Fatal(err)
				}
			}
		}

		if err := ReconcileValkeyRecovery(ctx); err != nil {
			t.Fatal(err)
		}
		record, err := GetTaskExecutionByTaskID(ctx, "missing-pending")
		if err != nil || record.Status != model.TaskExecutionStatusPending {
			t.Fatalf("no marker: record=%+v err=%v; want pending", record, err)
		}
		if err := db.Redis.Set(ctx, valkeyRecoveryKey, fixtureRecoveryEvent, 0).Err(); err != nil {
			t.Fatal(err)
		}
		if err := ReconcileValkeyRecovery(ctx); err != nil {
			t.Fatal(err)
		}
		if err := ReconcileValkeyRecovery(ctx); err != nil {
			t.Fatal(err)
		}
		if err := db.Redis.Get(ctx, valkeyRecoveryKey).Err(); !errors.Is(err, redis.Nil) {
			t.Errorf("recovery marker = %v; want redis.Nil", err)
		}
		for _, c := range cases {
			var got model.TaskExecution
			if err := database.Where("task_id = ?", c.id).First(&got).Error; err != nil {
				t.Fatal(err)
			}
			if got.Status != c.want || got.Payload != "test-payload" || got.Log != "durable-log" {
				t.Errorf("task %s: %+v; want %s and preserved data", c.id, got, c.want)
			}
			if c.want == model.TaskExecutionStatusFailed && (got.Retryable || got.FinishedAt == nil || got.ErrorMessage == "") {
				t.Errorf("task %s was not safely accounted: %+v", c.id, got)
			}
			if c.want != model.TaskExecutionStatusFailed && !got.Retryable {
				t.Errorf("task %s unexpectedly lost retry policy", c.id)
			}
		}
	})
}

func TestReconcileValkeyRecoveryKeepsEventOnSQLFailure(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, database *gorm.DB) {
		installRecoveryBroker(t)
		ctx := context.Background()
		if err := db.Redis.Set(ctx, valkeyRecoveryKey, fixtureRecoveryEvent, 0).Err(); err != nil {
			t.Fatal(err)
		}
		if err := database.Migrator().DropTable(&model.TaskExecution{}); err != nil {
			t.Fatal(err)
		}
		if err := ReconcileValkeyRecovery(ctx); err == nil {
			t.Fatal("reconciliation with missing SQL table succeeded")
		}
		if got, err := db.Redis.Get(ctx, valkeyRecoveryKey).Result(); err != nil || got != fixtureRecoveryEvent {
			t.Errorf("recovery marker = %q, %v; want unchanged event", got, err)
		}
	})
}

func TestWaitForValkeyRecovery(t *testing.T) {
	installRecoveryBroker(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if WaitForValkeyRecovery(ctx) {
		t.Fatal("detected recovery without a marker")
	}
	if err := db.Redis.Set(context.Background(), valkeyRecoveryKey, fixtureRecoveryEvent, 0).Err(); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if !WaitForValkeyRecovery(ctx) {
		t.Fatal("existing recovery marker not detected")
	}
}

func TestValkeyRecoveryRequiresStandaloneDBZero(t *testing.T) {
	installRecoveryBroker(t)
	ctx := context.Background()
	for _, tt := range []struct {
		name   string
		change func()
	}{
		{name: "cluster", change: func() { config.Config.Redis.ClusterMode = true }},
		{name: "sentinel", change: func() { config.Config.Redis.MasterName = "primary" }},
		{name: "nonzero database", change: func() { config.Config.Redis.DB = 1 }},
		{name: "multiple addresses", change: func() { config.Config.Redis.Addrs = []string{"a", "b"} }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			original := config.Config.Redis
			t.Cleanup(func() { config.Config.Redis = original })
			tt.change()
			if err := ReconcileValkeyRecovery(ctx); err == nil {
				t.Fatal("recovery accepted unsupported broker topology")
			}
		})
	}
}

func TestValkeyRecoveryRejectsMalformedEvent(t *testing.T) {
	installRecoveryBroker(t)
	ctx := context.Background()
	for _, event := range []string{"", "foreign", "./.openflare-quarantine.abc!23", "./.openflare-quarantine.ab/c23"} {
		if err := db.Redis.Set(ctx, valkeyRecoveryKey, event, 0).Err(); err != nil {
			t.Fatal(err)
		}
		if err := ReconcileValkeyRecovery(ctx); err == nil {
			t.Fatalf("recovery accepted invalid event %q", event)
		}
		if got, err := db.Redis.Get(ctx, valkeyRecoveryKey).Result(); err != nil || got != event {
			t.Fatalf("invalid marker modified: %q, %v", got, err)
		}
	}
}
