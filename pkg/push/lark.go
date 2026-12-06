// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package push

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/pkg/httppool"
)

func init() {
	Register("lark", &LarkPusher{})
}

const msgTypeInteractive = "interactive"

// LarkPusher 飞书 Webhook 机器人推送实现
type LarkPusher struct{}

type larkTextContent struct {
	Text string `json:"text"`
}

type larkCardHeaderTitle struct {
	Content string `json:"content"`
	Tag     string `json:"tag"`
}

type larkCardHeader struct {
	Template string              `json:"template"` // "blue", "orange", "red" etc.
	Title    larkCardHeaderTitle `json:"title"`
}

type larkCardElementText struct {
	Content string `json:"content"`
	Tag     string `json:"tag"` // "lark_md"
}

type larkCardElement struct {
	Tag  string              `json:"tag"` // "div"
	Text larkCardElementText `json:"text"`
}

type larkCardContent struct {
	Header   larkCardHeader    `json:"header"`
	Elements []larkCardElement `json:"elements"`
}

type larkMessageRequest struct {
	MessageType string           `json:"msg_type"`
	Timestamp   string           `json:"timestamp,omitempty"`
	Sign        string           `json:"sign,omitempty"`
	Content     larkTextContent  `json:"content,omitempty"`
	Card        *larkCardContent `json:"card,omitempty"`
}

type larkMessageResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

// Send 执行飞书消息发送
func (p *LarkPusher) Send(ctx context.Context, cfg Config, _ string, body map[string]any, template string, _ map[string]any) (string, error) {
	if cfg.URL == "" {
		return "", errors.New("lark: URL is required")
	}

	req := buildLarkRequest(body, template)

	if cfg.Secret != "" {
		timestamp := time.Now().Unix()
		req.Timestamp = strconv.FormatInt(timestamp, 10)
		req.Sign = larkSign(cfg.Secret, timestamp)
	}

	jsonData, err := json.Marshal(req)
	if err != nil {
		return "", fmt.Errorf("lark: marshal request failed: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, bytes.NewBuffer(jsonData))
	if err != nil {
		return "", fmt.Errorf("lark: create http request failed: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	client := httppool.NewClient(defaultHTTPClientTimeout)
	resp, err := client.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("lark: http request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("lark: http status %s", resp.Status)
	}

	var res larkMessageResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxUpstreamResponseBytes)).Decode(&res); err != nil {
		return "", fmt.Errorf("lark: decode response failed: %w", err)
	}
	if res.Code != 0 {
		return "", fmt.Errorf("lark: send message failed, code %d: %s", res.Code, res.Msg)
	}

	return "", nil
}

func buildLarkRequest(body map[string]any, template string) larkMessageRequest {
	if template == "" {
		title, content, level := extractMessageFields(body, "**%s**: %v", "\n")
		return larkMessageRequest{
			MessageType: msgTypeInteractive,
			Card:        buildLarkCard(title, content, level),
		}
	}

	rendered := ParseTemplate(template, body)
	var rawMap map[string]any
	if json.Unmarshal([]byte(rendered), &rawMap) == nil && rawMap != nil && rawMap["elements"] != nil {
		var customCard larkCardContent
		if json.Unmarshal([]byte(rendered), &customCard) == nil {
			return larkMessageRequest{
				MessageType: msgTypeInteractive,
				Card:        &customCard,
			}
		}
		return larkMessageRequest{
			MessageType: "text",
			Content:     larkTextContent{Text: rendered},
		}
	}

	var msg struct {
		Title   string `json:"title"`
		Content string `json:"content"`
		Level   string `json:"level"`
	}
	if json.Unmarshal([]byte(rendered), &msg) == nil && (msg.Title != "" || msg.Content != "") {
		title := msg.Title
		if title == "" {
			title = defaultTitle
		}
		level := strings.ToUpper(msg.Level)
		if level == "" {
			level = levelInfo
		}
		return larkMessageRequest{
			MessageType: msgTypeInteractive,
			Card:        buildLarkCard(title, msg.Content, level),
		}
	}

	return larkMessageRequest{
		MessageType: "text",
		Content:     larkTextContent{Text: rendered},
	}
}

func buildLarkCard(title, content, level string) *larkCardContent {
	headerColor := "blue"
	switch strings.ToUpper(level) {
	case "IMPORTANT":
		headerColor = "orange"
	case "CRITICAL":
		headerColor = "red"
	}
	return &larkCardContent{
		Header: larkCardHeader{
			Template: headerColor,
			Title: larkCardHeaderTitle{
				Content: title,
				Tag:     "plain_text",
			},
		},
		Elements: []larkCardElement{
			{
				Tag: "div",
				Text: larkCardElementText{
					Content: content,
					Tag:     "lark_md",
				},
			},
		},
	}
}

// ValidateConfig 校验飞书配置
func (p *LarkPusher) ValidateConfig(cfg Config) error {
	return validateHTTPURL(cfg.URL, true, "webhook URL is required", "webhook URL must start with http:// or https://")
}

func larkSign(secret string, timestamp int64) string {
	stringToSign := strconv.FormatInt(timestamp, 10) + "\n" + secret
	h := hmac.New(sha256.New, []byte(stringToSign))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}
