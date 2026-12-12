// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package iputil

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestParseAddressRange(t *testing.T) {
	for raw, want := range map[string]string{"192.0.2.1": "192.0.2.1/32", "2001:0db8::1": "2001:db8::1/128", "192.0.2.14/24": "192.0.2.0/24", "::ffff:192.0.2.7": "192.0.2.7/32", "::ffff:c000:020a/120": "192.0.2.0/24", "::ffff:192.0.2.1/96": "0.0.0.0/0", "::/80": "::/80", "::fffe:0:0/95": "::fffe:0:0/95", "::/0": "::/0"} {
		t.Run(raw, func(t *testing.T) {
			p, err := ParseAddressRange(raw)
			require.NoError(t, err)
			require.Equal(t, want, p.String())
		})
	}
	for _, raw := range []string{"", "::ffff:192.0.2.1/80", "::ffff:0:0/95", "2001:db8::1%lo", "fe80::1%eth0/64", "192.0.2.1:80", "192.0.2.%", "192.0.2.1/33", "[::1]", "010.0.0.1", "::/129", " 127.0.0.1"} {
		_, err := ParseAddressRange(raw)
		require.Error(t, err, raw)
	}
}
