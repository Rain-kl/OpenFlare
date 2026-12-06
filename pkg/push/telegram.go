// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/Rain-kl/OpenFlare/pkg/httppool"
)

func init() {
	Register("telegram", &TelegramPusher{})
}

// TelegramPusher Telegram 机器人推送实现
type TelegramPusher struct{}

type telegramMessageRequest struct {
	ChatID    string `json:"chat_id"`
	Text      string `json:"text"`
	ParseMode string `json:"parse_mode,omitempty"`
}

type telegramErrorResponse struct {
	Ok          bool   `json:"ok"`
	ErrorCode   int    `json:"error_code"`
	Description string `json:"description"`
}

// Send 执行 Telegram 消息发送
func (p *TelegramPusher) Send(ctx context.Context, cfg Config, target string, body map[string]any, template string, _ map[string]any) (string, error) {
	if cfg.Secret == "" {
		return "", errors.New("telegram: Bot Token (Secret) is required")
	}

	chatID := target
	if chatID == "" {
		chatID = cfg.Key
	}
	if chatID == "" {
		return "", errors.New("telegram: chat_id (target or default Key) is required")
	}

	baseURL := cfg.URL
	if baseURL == "" {
		baseURL = "https://api.telegram.org"
	}
	baseURL = strings.TrimSuffix(baseURL, "/")

	title, content, level := extractMessageFields(body, "<b>%s</b>: %v", "\n")
	htmlText, plainText := buildTelegramTexts(title, content, level, body, template)

	if err := p.sendMessage(ctx, baseURL, cfg.Secret, chatID, htmlText, "HTML"); err != nil {
		if fallbackErr := p.sendMessage(ctx, baseURL, cfg.Secret, chatID, plainText, ""); fallbackErr != nil {
			return "", fmt.Errorf("telegram: send message failed (fallback also failed): %w (original HTML error: %v)", fallbackErr, err)
		}
	}

	return "", nil
}

func buildTelegramTexts(title, content, level string, body map[string]any, template string) (htmlText, plainText string) {
	if template != "" {
		rendered := ParseTemplate(template, body)
		return rendered, rendered
	}
	return fmt.Sprintf("<b>[%s] %s</b>\n\n%s", escapeHTML(level), escapeHTML(title), escapeHTML(content)),
		fmt.Sprintf("[%s] %s\n\n%s", level, title, content)
}

// ValidateConfig 校验 Telegram 配置
func (p *TelegramPusher) ValidateConfig(cfg Config) error {
	if cfg.Secret == "" {
		return errors.New("bot Token (Secret) is required")
	}
	return validateHTTPURL(cfg.URL, false, "", "API base URL must start with http:// or https://")
}

func (p *TelegramPusher) sendMessage(ctx context.Context, baseURL, token, chatID, text, parseMode string) error {
	apiURL := fmt.Sprintf("%s/bot%s/sendMessage", baseURL, token)

	reqPayload := telegramMessageRequest{
		ChatID:    chatID,
		Text:      text,
		ParseMode: parseMode,
	}

	jsonData, err := json.Marshal(reqPayload)
	if err != nil {
		return fmt.Errorf("marshal request failed: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewBuffer(jsonData))
	if err != nil {
		return fmt.Errorf("create http request failed: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	client := httppool.NewClient(defaultHTTPClientTimeout)
	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("http request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		var errRes telegramErrorResponse
		if decodeErr := json.NewDecoder(io.LimitReader(resp.Body, maxUpstreamResponseBytes)).Decode(&errRes); decodeErr == nil {
			return fmt.Errorf("http status %d: %s", resp.StatusCode, errRes.Description)
		}
		return fmt.Errorf("http status %s", resp.Status)
	}

	return nil
}

func escapeHTML(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}
