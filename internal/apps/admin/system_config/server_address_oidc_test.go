// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package system_config

import (
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUpdateServerAddressRejectsInvalidWhenOIDCRouteExists(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, conn.Create(&fixtures.ProxyRoute{
			SiteName: "disabled-oidc", OriginURL: "https://origin.example.com",
			Enabled: false, EnableHTTPS: true, SiteAuthTTLHours: 24,
			SiteOIDCSourceID: 9, SiteOIDCIssuer: "https://issuer.example.com",
			SiteOIDCSubjects: "[]", SiteOIDCEmails: "[]",
		}).Error)
		for _, invalid := range []string{
			"http://panel.example.com",
			"https://a.example.com,https://b.example.com",
			"https://panel.example.com:0",
			"https://panel.example.com:99999",
		} {
			err := updateSystemConfig(ctx, model.ConfigKeyServerAddress, UpdateSystemConfigRequest{Value: invalid})
			require.Error(t, err, "expected invalid %q to be rejected", invalid)
		}
		require.NoError(t, updateSystemConfig(ctx, model.ConfigKeyServerAddress, UpdateSystemConfigRequest{Value: "https://panel.example.com:8443/"}))
		cfg, err := settings.GetAdminSystemConfigByKey(ctx, model.ConfigKeyServerAddress)
		require.NoError(t, err)
		assert.Equal(t, "https://panel.example.com:8443", cfg.Value)
	})
}
