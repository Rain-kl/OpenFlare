// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package push

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/smtp"

	"github.com/Rain-kl/OpenFlare/pkg/mail"
	"github.com/Rain-kl/OpenFlare/pkg/util"
)

func init() {
	Register("email", &EmailPusher{})
}

// EmailPusher 极简 SMTP 邮件推送实现 (静态、解耦)
type EmailPusher struct{}

// Send 发送邮件
func (p *EmailPusher) Send(ctx context.Context, cfg Config, target string, body map[string]any, _ string, ext map[string]any) (string, error) {
	if cfg.URL == "" || cfg.Key == "" || cfg.Secret == "" {
		return "", errors.New("email: SMTP configuration (url, key, secret) is incomplete")
	}
	if target == "" {
		return "", errors.New("email: target email address is required")
	}

	title, content, _ := extractMessageFields(body, "<p><b>%s</b>: %v</p>", "")

	from := cfg.Key
	fromName := "System Notification"
	if ext != nil {
		if fn, ok := ext["from_name"].(string); ok && fn != "" {
			fromName = fn
		}
	}

	subjectHeader := fmt.Sprintf("Subject: %s\r\n", mail.SanitizeHeaderValue(title))
	fromHeader := fmt.Sprintf("From: %s <%s>\r\n", mail.SanitizeHeaderValue(fromName), mail.SanitizeHeaderValue(from))
	toHeader := fmt.Sprintf("To: %s\r\n", mail.SanitizeHeaderValue(target))
	mimeHeader := "MIME-version: 1.0;\r\nContent-Type: text/html; charset=\"UTF-8\";\r\n\r\n"

	htmlBody := fmt.Sprintf(`<html><body><h2>%s</h2><div>%s</div></body></html>`, title, content)
	msg := []byte(fromHeader + toHeader + subjectHeader + mimeHeader + htmlBody + "\r\n")

	host, port, err := net.SplitHostPort(cfg.URL)
	if err != nil {
		host = cfg.URL
		port = "25"
	}

	auth := smtp.PlainAuth("", cfg.Key, cfg.Secret, host)
	errChan := make(chan error, 1)
	util.Go(func() {
		errChan <- smtp.SendMail(net.JoinHostPort(host, port), auth, from, []string{target}, msg)
	})

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case err := <-errChan:
		if err != nil {
			return "", fmt.Errorf("email: send smtp mail failed: %w", err)
		}
	}

	return "", nil
}

// ValidateConfig 校验邮件 SMTP 配置
func (p *EmailPusher) ValidateConfig(cfg Config) error {
	if cfg.URL == "" {
		return errors.New("SMTP host:port is required")
	}
	if cfg.Key == "" {
		return errors.New("SMTP username is required")
	}
	if cfg.Secret == "" {
		return errors.New("SMTP password is required")
	}
	return nil
}
