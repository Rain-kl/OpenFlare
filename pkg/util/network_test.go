// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package util

import (
	"net"
	"testing"
)

func TestPrivateIPv4FromAddr(t *testing.T) {
	tests := []struct {
		name   string
		addr   net.Addr
		wantIP string
		wantOK bool
	}{
		{
			name:   "loopback rejected",
			addr:   &net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)},
			wantOK: false,
		},
		{
			name:   "public IPv4 rejected",
			addr:   &net.IPNet{IP: net.ParseIP("8.8.8.8"), Mask: net.CIDRMask(24, 32)},
			wantOK: false,
		},
		{
			name:   "IPv6 rejected",
			addr:   &net.IPNet{IP: net.ParseIP("fd00::1"), Mask: net.CIDRMask(64, 128)},
			wantOK: false,
		},
		{
			name:   "non-IPNet rejected",
			addr:   &net.IPAddr{IP: net.ParseIP("10.0.0.1")},
			wantOK: false,
		},
		{
			name:   "RFC1918 10/8 accepted",
			addr:   &net.IPNet{IP: net.ParseIP("10.0.0.1"), Mask: net.CIDRMask(8, 32)},
			wantIP: "10.0.0.1",
			wantOK: true,
		},
		{
			name:   "RFC1918 172.16/12 accepted",
			addr:   &net.IPNet{IP: net.ParseIP("172.16.5.4"), Mask: net.CIDRMask(16, 32)},
			wantIP: "172.16.5.4",
			wantOK: true,
		},
		{
			name:   "RFC1918 192.168/16 accepted",
			addr:   &net.IPNet{IP: net.ParseIP("192.168.1.10"), Mask: net.CIDRMask(24, 32)},
			wantIP: "192.168.1.10",
			wantOK: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := privateIPv4FromAddr(tt.addr)
			if ok != tt.wantOK || got != tt.wantIP {
				t.Fatalf("privateIPv4FromAddr() = (%q, %v), want (%q, %v)", got, ok, tt.wantIP, tt.wantOK)
			}
		})
	}
}
