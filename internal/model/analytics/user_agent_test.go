// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package analytics

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseBrowserName(t *testing.T) {
	tests := []struct {
		name string
		ua   string
		want string
	}{
		{name: "chrome", ua: "Mozilla/5.0 Chrome/120.0.0.0", want: "Chrome"},
		{name: "firefox", ua: "Mozilla/5.0 Firefox/121.0", want: "Firefox"},
		{name: "safari", ua: "Mozilla/5.0 Safari/605.1.15", want: "Safari"},
		{name: "edge", ua: "Mozilla/5.0 Edg/120.0.0.0", want: "Edge"},
		{name: "wechat", ua: "MicroMessenger/8.0", want: "WeChat"},
		{name: "postman", ua: "PostmanRuntime/7.36.0", want: "Postman"},
		{name: "cli", ua: "curl/8.0", want: "CLI"},
		{name: "other", ua: "CustomClient/1.0", want: "Other"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ParseBrowserName(tt.ua))
		})
	}
}

func TestParseOSName(t *testing.T) {
	tests := []struct {
		name string
		ua   string
		want string
	}{
		{name: "android", ua: "Mozilla/5.0 (Linux; Android 14)", want: "Android"},
		{name: "ios", ua: "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0)", want: "iOS"},
		{name: "windows", ua: "Mozilla/5.0 (Windows NT 10.0; Win64; x64)", want: "Windows"},
		{name: "macos", ua: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", want: "macOS"},
		{name: "linux", ua: "Mozilla/5.0 (X11; Linux x86_64)", want: "Linux"},
		{name: "bot", ua: "Googlebot/2.1", want: "Bot"},
		{name: "empty", ua: "", want: "Unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ParseOSName(tt.ua))
		})
	}
}

func TestParseDeviceType(t *testing.T) {
	tests := []struct {
		name string
		ua   string
		want string
	}{
		{name: "bot_cli", ua: "curl/8.4.0", want: "Bot"},
		{name: "ipad", ua: "Mozilla/5.0 (iPad; CPU OS 17_0)", want: "Tablet"},
		{name: "android_tablet", ua: "Mozilla/5.0 (Linux; Android 13; Pixel Tablet)", want: "Tablet"},
		{name: "android_mobile", ua: "Mozilla/5.0 (Linux; Android 14; Mobile)", want: "Mobile"},
		{name: "desktop", ua: "Mozilla/5.0 (Windows NT 10.0; Win64; x64)", want: "Desktop"},
		{name: "empty", ua: "", want: "Unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ParseDeviceType(tt.ua))
		})
	}
}
