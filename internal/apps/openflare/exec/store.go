// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package exec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/redis/go-redis/v9"
)

const (
	maxExecHistoryCount  = 20
	execKVEntriesPerItem = 2
	execHistoryListKey   = "openflare:{exec}:history"
	execTaskKeyPrefix    = "openflare:{exec}:task:"
	execResultsKeyPrefix = "openflare:{exec}:results:"
)

type taskRecord struct {
	TaskID    string    `json:"task_id"`
	Command   string    `json:"command"`
	Clients   []string  `json:"clients"`
	CreatedBy uint      `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

type taskResultRecord struct {
	Result     string     `json:"result"`
	ExitCode   *int       `json:"exit_code"`
	FinishedAt *time.Time `json:"finished_at"`
}

var (
	pushAndTrimExecHistoryScript = redis.NewScript(`
redis.call('LPUSH', KEYS[1], ARGV[1])
local overflow = redis.call('LRANGE', KEYS[1], tonumber(ARGV[2]), -1)
if #overflow > 0 then
	redis.call('LTRIM', KEYS[1], 0, tonumber(ARGV[2]) - 1)
end
return overflow
`)

	saveExecResultScript = redis.NewScript(`
if redis.call('HEXISTS', KEYS[1], ARGV[1]) == 0 then
	return 0
end
redis.call('HSET', KEYS[1], ARGV[1], ARGV[2])
return 1
`)

	deleteExecTaskScript = redis.NewScript(`
local removed = redis.call('LREM', KEYS[1], 0, ARGV[1])
local deletedTask = redis.call('DEL', KEYS[2])
local deletedResults = redis.call('DEL', KEYS[3])
if removed == 0 and deletedTask == 0 and deletedResults == 0 then
	return 0
end
return 1
`)
)

func execHistoryKey() string {
	return db.PrefixedKey(execHistoryListKey)
}

func execTaskKey(taskID string) string {
	return db.PrefixedKey(execTaskKeyPrefix + taskID)
}

func execResultsKey(taskID string) string {
	return db.PrefixedKey(execResultsKeyPrefix + taskID)
}

func createExecTask(ctx context.Context, task *taskRecord, initialResults map[string]taskResultRecord) error {
	client := db.Redis
	if client == nil {
		return ErrStorageUnavailable
	}

	taskBytes, err := json.Marshal(task)
	if err != nil {
		return fmt.Errorf("marshal exec task %s: %w", task.TaskID, err)
	}

	resultFields := make([]any, 0, len(initialResults)*execKVEntriesPerItem)
	for clientID, rec := range initialResults {
		encoded, marshalErr := json.Marshal(rec)
		if marshalErr != nil {
			return fmt.Errorf("marshal exec result %s/%s: %w", task.TaskID, clientID, marshalErr)
		}
		resultFields = append(resultFields, clientID, string(encoded))
	}

	taskKey := execTaskKey(task.TaskID)
	resultsKey := execResultsKey(task.TaskID)

	// Store task metadata and per-node result fields before indexing so list readers never observe half-written entries.
	pipe := client.TxPipeline()
	pipe.Set(ctx, taskKey, string(taskBytes), 0)
	if len(resultFields) > 0 {
		pipe.HSet(ctx, resultsKey, resultFields...)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		_ = client.Del(context.WithoutCancel(ctx), taskKey, resultsKey).Err()
		return err
	}

	overflow, err := pushAndTrimExecHistoryScript.Run(ctx, client, []string{execHistoryKey()}, task.TaskID, maxExecHistoryCount).StringSlice()
	if err != nil && !errors.Is(err, redis.Nil) {
		_ = client.Del(context.WithoutCancel(ctx), taskKey, resultsKey).Err()
		return err
	}

	if len(overflow) > 0 {
		evictKeys := make([]string, 0, len(overflow)*execKVEntriesPerItem)
		for _, oldID := range overflow {
			if oldID == "" || oldID == task.TaskID {
				continue
			}
			evictKeys = append(evictKeys, execTaskKey(oldID), execResultsKey(oldID))
		}
		if len(evictKeys) > 0 {
			if delErr := client.Del(ctx, evictKeys...).Err(); delErr != nil {
				logger.WarnF(ctx, "[Exec] failed to evict overflow exec task keys: %v", delErr)
			}
		}
	}

	return nil
}

func saveExecTaskResult(ctx context.Context, taskID, clientID, result string, exitCode int, finishedAt time.Time) error {
	client := db.Redis
	if client == nil {
		return ErrStorageUnavailable
	}

	finishedUTC := finishedAt.UTC()
	code := exitCode
	encoded, err := json.Marshal(taskResultRecord{
		Result:     result,
		ExitCode:   &code,
		FinishedAt: &finishedUTC,
	})
	if err != nil {
		return fmt.Errorf("marshal exec result %s/%s: %w", taskID, clientID, err)
	}

	updated, err := saveExecResultScript.Run(ctx, client, []string{execResultsKey(taskID)}, clientID, string(encoded)).Int()
	if err != nil {
		return err
	}
	if updated == 0 {
		return ErrTaskNotFound
	}
	return nil
}

func getExecTaskByID(ctx context.Context, taskID string) (*taskRecord, map[string]taskResultRecord, error) {
	client := db.Redis
	if client == nil {
		return nil, nil, ErrStorageUnavailable
	}

	pipe := client.Pipeline()
	taskCmd := pipe.Get(ctx, execTaskKey(taskID))
	resultsCmd := pipe.HGetAll(ctx, execResultsKey(taskID))
	_, err := pipe.Exec(ctx)
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, nil, err
	}

	rawTask, taskErr := taskCmd.Result()
	if errors.Is(taskErr, redis.Nil) || rawTask == "" {
		return nil, nil, ErrTaskNotFound
	}
	if taskErr != nil {
		return nil, nil, taskErr
	}

	var task taskRecord
	if err := json.Unmarshal([]byte(rawTask), &task); err != nil {
		return nil, nil, fmt.Errorf("decode exec task %s: %w", taskID, err)
	}

	rawResults, resErr := resultsCmd.Result()
	if resErr != nil && !errors.Is(resErr, redis.Nil) {
		return nil, nil, resErr
	}

	results, err := decodeTaskResults(taskID, rawResults)
	if err != nil {
		return nil, nil, err
	}
	return &task, results, nil
}

func listExecTasks(ctx context.Context, limit int) ([]*taskRecord, map[string]map[string]taskResultRecord, error) {
	client := db.Redis
	if client == nil {
		return nil, nil, ErrStorageUnavailable
	}

	if limit <= 0 || limit > maxExecHistoryCount {
		limit = maxExecHistoryCount
	}

	taskIDs, err := client.LRange(ctx, execHistoryKey(), 0, int64(limit-1)).Result()
	if err != nil {
		return nil, nil, err
	}
	if len(taskIDs) == 0 {
		return []*taskRecord{}, map[string]map[string]taskResultRecord{}, nil
	}

	type queuedTaskCmds struct {
		taskID     string
		taskCmd    *redis.StringCmd
		resultsCmd *redis.MapStringStringCmd
	}

	pipe := client.Pipeline()
	cmds := make([]queuedTaskCmds, 0, len(taskIDs))
	for _, taskID := range taskIDs {
		if taskID == "" {
			continue
		}
		cmds = append(cmds, queuedTaskCmds{
			taskID:     taskID,
			taskCmd:    pipe.Get(ctx, execTaskKey(taskID)),
			resultsCmd: pipe.HGetAll(ctx, execResultsKey(taskID)),
		})
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return nil, nil, err
	}

	tasks := make([]*taskRecord, 0, len(cmds))
	resultsByTask := make(map[string]map[string]taskResultRecord, len(cmds))
	for _, item := range cmds {
		rawTask, taskErr := item.taskCmd.Result()
		if errors.Is(taskErr, redis.Nil) || rawTask == "" {
			continue
		}
		if taskErr != nil {
			return nil, nil, taskErr
		}
		var task taskRecord
		if err := json.Unmarshal([]byte(rawTask), &task); err != nil {
			return nil, nil, fmt.Errorf("decode exec task %s: %w", item.taskID, err)
		}
		rawResults, resErr := item.resultsCmd.Result()
		if resErr != nil && !errors.Is(resErr, redis.Nil) {
			return nil, nil, resErr
		}
		decodedResults, err := decodeTaskResults(item.taskID, rawResults)
		if err != nil {
			return nil, nil, err
		}
		tasks = append(tasks, &task)
		resultsByTask[task.TaskID] = decodedResults
	}

	return tasks, resultsByTask, nil
}

func deleteExecTask(ctx context.Context, taskID string) error {
	client := db.Redis
	if client == nil {
		return ErrStorageUnavailable
	}

	deleted, err := deleteExecTaskScript.Run(
		ctx,
		client,
		[]string{execHistoryKey(), execTaskKey(taskID), execResultsKey(taskID)},
		taskID,
	).Int()
	if err != nil {
		return err
	}
	if deleted == 0 {
		return ErrTaskNotFound
	}
	return nil
}

func decodeTaskResults(taskID string, raw map[string]string) (map[string]taskResultRecord, error) {
	out := make(map[string]taskResultRecord, len(raw))
	for clientID, encoded := range raw {
		var rec taskResultRecord
		if err := json.Unmarshal([]byte(encoded), &rec); err != nil {
			return nil, fmt.Errorf("decode exec result %s/%s: %w", taskID, clientID, err)
		}
		out[clientID] = rec
	}
	return out, nil
}
