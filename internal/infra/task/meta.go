// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package task

import (
	"sync"
	"time"
)

// TaskParam 任务参数定义
//
//nolint:revive // TaskParam 保留完整名称以避免与通用 Param 混淆
type TaskParam struct {
	Name        string `json:"name"`        // 参数键名
	Label       string `json:"label"`       // 显示名称
	Type        string `json:"type"`        // 类型：string, text, number, boolean
	Required    bool   `json:"required"`    // 是否必填
	Placeholder string `json:"placeholder"` // 占位符
	Description string `json:"description"` // 描述
}

// TaskMeta 任务元数据
//
//nolint:revive // TaskMeta 保留完整名称以避免与通用 Meta 混淆
type TaskMeta struct {
	Type         string        `json:"type"`
	AsynqTask    string        `json:"asynq_task"`
	Name         string        `json:"name"`
	Description  string        `json:"description"`
	SupportsTime bool          `json:"supports_time"`
	MaxRetry     int           `json:"max_retry"`
	Queue        string        `json:"queue"`
	Retryable    bool          `json:"retryable"` // 是否支持手动重试
	Timeout      time.Duration `json:"-"`         // 零值使用 Asynq 默认执行时限
	InternalOnly bool          `json:"-"`         // 是否仅允许内部业务入口调度
	Params       []TaskParam   `json:"params,omitempty"`
}

var (
	dispatchableTasksMutex sync.RWMutex
	dispatchableTasks      []TaskMeta
)

// Definition bundles a task type identifier, its execution handler, and admin catalog metadata.
type Definition struct {
	Type    string
	Handler TaskHandler
	Meta    TaskMeta
}

// RegisterAll registers task handlers and their metadata together.
func RegisterAll(defs ...Definition) {
	for _, def := range defs {
		RegisterHandler(def.Type, def.Handler)
		RegisterTaskMeta(def.Meta)
	}
}

// RegisterTaskMeta 注册任务元数据到全局列表
func RegisterTaskMeta(meta TaskMeta) {
	dispatchableTasksMutex.Lock()
	defer dispatchableTasksMutex.Unlock()
	for _, t := range dispatchableTasks {
		if t.Type == meta.Type {
			return
		}
	}
	dispatchableTasks = append(dispatchableTasks, meta)
}

// GetDispatchableTasks 获取允许通过通用 Admin 入口调度的元数据列表。
func GetDispatchableTasks() []TaskMeta {
	dispatchableTasksMutex.RLock()
	defer dispatchableTasksMutex.RUnlock()

	metas := make([]TaskMeta, 0, len(dispatchableTasks))
	for _, meta := range dispatchableTasks {
		if meta.InternalOnly {
			continue
		}
		metas = append(metas, meta)
	}
	return metas
}

// GetTaskMeta 根据任务类型获取元数据
func GetTaskMeta(taskType string) *TaskMeta {
	dispatchableTasksMutex.RLock()
	defer dispatchableTasksMutex.RUnlock()
	for _, t := range dispatchableTasks {
		if t.Type == taskType {
			copied := t
			return &copied
		}
	}
	return nil
}

// GetTaskMetaByAsynqTask 根据 Asynq 任务名称获取元数据
func GetTaskMetaByAsynqTask(asynqTask string) *TaskMeta {
	dispatchableTasksMutex.RLock()
	defer dispatchableTasksMutex.RUnlock()
	for _, t := range dispatchableTasks {
		if t.AsynqTask == asynqTask {
			copied := t
			return &copied
		}
	}
	return nil
}

// GetRegisteredAsynqTasks 返回所有已注册的 Asynq 任务名称，以便动态注册路由
func GetRegisteredAsynqTasks() []string {
	handlerMu.RLock()
	defer handlerMu.RUnlock()

	keys := make([]string, 0, len(handlerRegistry))
	for k := range handlerRegistry {
		keys = append(keys, k)
	}
	return keys
}
