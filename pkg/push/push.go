// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package push 提供解耦的、无外部业务依赖 of 通知推送底层实现
package push

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultTitle             = "System notification"
	levelInfo                = "INFO"
	defaultHTTPClientTimeout = 10 * time.Second
	maxUpstreamResponseBytes = 4096
)

// Config 基础通知渠道配置
type Config struct {
	Channel string         `json:"channel"`          // 渠道名称，例如 "lark", "custom", "email" 等，唯一标识
	URL     string         `json:"url,omitempty"`    // Webhook 地址或 SMTP 地址
	Secret  string         `json:"secret,omitempty"` // 签名密钥或 SMTP 密码/Token
	Key     string         `json:"key,omitempty"`    // AppID 或 SMTP 用户名
	Ext     map[string]any `json:"ext,omitempty"`    // 预留拓展 JSON 配置
}

// Pusher 通知推送渠道接口
type Pusher interface {
	// Send 发送通知消息
	// target: 发送目标 (如邮箱地址或特定用户标识；若为 bot 机器人此项为空)
	// body: 消息体数据 (含默认字段如 title, content, level)
	// template: 消息卡片/模板 JSON (可选)
	// ext: 预留的单次发送拓展数据
	// 返回 upstreamResp: 上游服务返回的响应内容（如 Webhook 响应体），用于任务日志审计；无响应时为空字符串
	Send(ctx context.Context, cfg Config, target string, body map[string]any, template string, ext map[string]any) (upstreamResp string, err error)

	// ValidateConfig 校验渠道配置合法性
	ValidateConfig(cfg Config) error
}

var (
	pushersMu sync.RWMutex
	pushers   = make(map[string]Pusher)
)

// Register 注册一个推送渠道实现
func Register(channelType string, pusher Pusher) {
	pushersMu.Lock()
	defer pushersMu.Unlock()
	if pusher == nil {
		panic("push: Register pusher is nil")
	}
	pushers[channelType] = pusher
}

// GetPusher 获取指定类型的推送渠道实现
func GetPusher(channelType string) (Pusher, error) {
	pushersMu.RLock()
	defer pushersMu.RUnlock()
	pusher, ok := pushers[channelType]
	if !ok {
		return nil, fmt.Errorf("push: unknown channel type %q", channelType)
	}
	return pusher, nil
}

func validateHTTPURL(rawURL string, required bool, requiredMsg, prefixMsg string) error {
	if rawURL == "" {
		if required {
			return errors.New(requiredMsg)
		}
		return nil
	}
	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		return errors.New(prefixMsg)
	}
	return nil
}

func extractMessageFields(body map[string]any, fieldFmt, joinSep string) (title, content, level string) {
	title = defaultTitle
	if t, ok := body["title"].(string); ok && t != "" {
		title = t
	}

	if c, ok := body["content"].(string); ok && c != "" {
		content = c
	} else if len(body) > 0 {
		keys := make([]string, 0, len(body))
		for k := range body {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf(fieldFmt, k, body[k]))
		}
		content = strings.Join(parts, joinSep)
	}

	level = levelInfo
	if l, ok := body["level"].(string); ok && l != "" {
		level = strings.ToUpper(l)
	}
	return title, content, level
}
