// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"testing"

	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStartupWarnings(t *testing.T) {
	standalone := cpdns.InstanceView{Mode: model.DNSInstanceModeStandalone}
	legacy := cpdns.InstanceView{Mode: legacyEmbeddedMode}

	tests := []struct {
		name      string
		settings  SettingsView
		instances []cpdns.InstanceView
		wantLen   int
		contains  []string
	}{
		{
			name:      "disabled emits no warnings",
			settings:  SettingsView{Enabled: false, DelegationDomain: "sdns.example.com"},
			instances: []cpdns.InstanceView{legacy},
			wantLen:   0,
		},
		{
			name:     "fresh install without delegation or legacy rows emits no warnings",
			settings: SettingsView{Enabled: true},
			wantLen:  0,
		},
		{
			name:      "rolling restart with standalone instance offline emits no warning",
			settings:  SettingsView{Enabled: true, DelegationDomain: "sdns.example.com"},
			instances: []cpdns.InstanceView{standalone},
			wantLen:   0,
		},
		{
			name:      "legacy embedded row triggers retirement warning",
			settings:  SettingsView{Enabled: true},
			instances: []cpdns.InstanceView{standalone, legacy},
			wantLen:   1,
			contains:  []string{"1 legacy embedded instance record(s)"},
		},
		{
			name:      "delegation configured without standalone instance warns alongside legacy row",
			settings:  SettingsView{Enabled: true, DelegationDomain: "sdns.example.com"},
			instances: []cpdns.InstanceView{legacy},
			wantLen:   2,
			contains:  []string{"embedded SmartDNS has been retired", "sdns.example.com"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := startupWarnings(tc.settings, tc.instances)
			require.Len(t, got, tc.wantLen)
			for i, needle := range tc.contains {
				assert.Contains(t, got[i], needle)
			}
		})
	}
}
