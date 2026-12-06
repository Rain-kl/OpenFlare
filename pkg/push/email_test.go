// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package push

import (
	"bufio"
	"context"
	"net"
	"net/textproto"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEmailPusher_SendAndValidate(t *testing.T) {
	pusher := &EmailPusher{}
	require.Error(t, pusher.ValidateConfig(Config{URL: "", Key: "u", Secret: "p"}))
	require.Error(t, pusher.ValidateConfig(Config{URL: "127.0.0.1:25", Key: "", Secret: "p"}))
	require.Error(t, pusher.ValidateConfig(Config{URL: "127.0.0.1:25", Key: "u", Secret: ""}))
	require.NoError(t, pusher.ValidateConfig(Config{URL: "127.0.0.1:25", Key: "u", Secret: "p"}))

	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = l.Close() }()

	received := make(chan string, 1)
	go func() {
		conn, acceptErr := l.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()

		w := bufio.NewWriter(conn)
		tp := textproto.NewReader(bufio.NewReader(conn))
		send := func(line string) {
			_, _ = w.WriteString(line + "\r\n")
			_ = w.Flush()
		}

		send("220 mock SMTP ready")
		_, _ = tp.ReadLine() // EHLO
		send("250-mock\r\n250 AUTH PLAIN")
		_, _ = tp.ReadLine() // AUTH
		send("235 OK")
		_, _ = tp.ReadLine() // MAIL FROM
		send("250 OK")
		_, _ = tp.ReadLine() // RCPT TO
		send("250 OK")
		_, _ = tp.ReadLine() // DATA
		send("354 Start mail input")

		var body strings.Builder
		for {
			line, readErr := tp.ReadLine()
			if readErr != nil || line == "." {
				break
			}
			body.WriteString(line + "\n")
		}
		received <- body.String()
		send("250 OK")
		_, _ = tp.ReadLine() // QUIT
		send("221 Bye")
	}()

	_, err = pusher.Send(context.Background(), Config{
		Channel: "email",
		URL:     l.Addr().String(),
		Key:     "sender@example.com",
		Secret:  "secret",
	}, "ops@example.com", map[string]any{
		"title":   "Alert<script>x</script>\r\nBcc: evil@example.com",
		"content": "Disk full <img src=x onerror=alert(1)>",
	}, "", map[string]any{"from_name": "OpenFlare"})
	require.NoError(t, err)

	rawMsg := <-received
	headers, _, _ := strings.Cut(rawMsg, "\n\n")
	require.Contains(t, headers, "Subject: Alert<script>x</script>Bcc: evil@example.com")
	require.NotContains(t, headers, "\nBcc: evil@example.com")
	require.Contains(t, headers, "From: OpenFlare <sender@example.com>")
	require.Contains(t, rawMsg, "&lt;script&gt;x&lt;/script&gt;")
	require.Contains(t, rawMsg, "Disk full &lt;img src=x onerror=alert(1)&gt;")
	require.NotContains(t, rawMsg, "<img src=x")
}
