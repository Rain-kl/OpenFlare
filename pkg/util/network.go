// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package util

import (
	"log/slog"
	"net"
)

// GetIP returns the first private IPv4 address found on the local network interfaces.
func GetIP() string {
	ips, err := net.InterfaceAddrs()
	if err != nil {
		slog.Error("get interface addresses failed", "error", err)
		return ""
	}

	for _, a := range ips {
		if candidate, ok := privateIPv4FromAddr(a); ok {
			return candidate
		}
	}
	return ""
}

func privateIPv4FromAddr(addr net.Addr) (string, bool) {
	ipNet, ok := addr.(*net.IPNet)
	if !ok || ipNet.IP.IsLoopback() {
		return "", false
	}
	ip4 := ipNet.IP.To4()
	if ip4 == nil || !ip4.IsPrivate() {
		return "", false
	}
	return ip4.String(), true
}
