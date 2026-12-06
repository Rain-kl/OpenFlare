// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package push

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"html"
	"net"
	"net/smtp"
	"sort"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/pkg/mail"
)

const defaultEmailSMTPTimeout = 30 * time.Second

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

	title, content := buildEscapedEmailFields(body)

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

	htmlBody := fmt.Sprintf(`<html><body><h2>%s</h2><div>%s</div></body></html>`, html.EscapeString(title), content)
	msg := []byte(fromHeader + toHeader + subjectHeader + mimeHeader + htmlBody + "\r\n")

	host, port, err := net.SplitHostPort(cfg.URL)
	if err != nil {
		host = cfg.URL
		port = "25"
	}

	auth := smtp.PlainAuth("", cfg.Key, cfg.Secret, host)
	if err := sendSMTPWithContext(ctx, net.JoinHostPort(host, port), host, auth, from, []string{target}, msg); err != nil {
		return "", fmt.Errorf("email: send smtp mail failed: %w", err)
	}

	return "", nil
}

func buildEscapedEmailFields(body map[string]any) (title, escapedHTMLContent string) {
	title = defaultTitle
	if t, ok := body["title"].(string); ok && t != "" {
		title = t
	}

	if c, ok := body["content"].(string); ok && c != "" {
		return title, strings.ReplaceAll(html.EscapeString(c), "\n", "<br/>")
	}

	if len(body) > 0 {
		keys := make([]string, 0, len(body))
		for k := range body {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("<p><b>%s</b>: %s</p>", html.EscapeString(k), html.EscapeString(fmt.Sprint(body[k]))))
		}
		escapedHTMLContent = strings.Join(parts, "")
	}
	return title, escapedHTMLContent
}

func sendSMTPWithContext(ctx context.Context, addr, host string, auth smtp.Auth, from string, to []string, msg []byte) error {
	dialCtx := ctx
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		dialCtx, cancel = context.WithTimeout(ctx, defaultEmailSMTPTimeout)
		defer cancel()
	}

	conn, err := (&net.Dialer{Timeout: defaultEmailSMTPTimeout}).DialContext(dialCtx, "tcp", addr)
	if err != nil {
		return err
	}
	if deadline, ok := dialCtx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-dialCtx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	client, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer func() { _ = client.Close() }()

	if ok, _ := client.Extension("STARTTLS"); ok {
		if err := client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
	}
	if auth != nil {
		if ok, _ := client.Extension("AUTH"); ok {
			if err := client.Auth(auth); err != nil {
				return err
			}
		}
	}
	if err := client.Mail(from); err != nil {
		return err
	}
	for _, rcpt := range to {
		if err := client.Rcpt(rcpt); err != nil {
			return err
		}
	}
	wc, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := wc.Write(msg); err != nil {
		_ = wc.Close()
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}
	return client.Quit()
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
