// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package option

import (
	"context"
	"sync/atomic"
	"testing"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/infra/sqlite"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb"
	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupOptionTestDB(t *testing.T) func() {
	t.Helper()

	sqliteDB, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	require.NoError(t, err)
	require.NoError(t, sqliteDB.AutoMigrate(&model.SystemConfig{}))

	db.SetDB(sqliteDB)

	// 预填充一些业务配置用于测试
	seedConfigs := []model.SystemConfig{
		{Key: "geoip_provider", Value: "ipinfo", Type: "business", Visibility: 0},
		{Key: "uptime_kuma_password", Value: "secret-pwd", Type: "business", Visibility: 0},
	}
	for _, cfg := range seedConfigs {
		require.NoError(t, sqliteDB.Create(&cfg).Error)
	}

	return func() {
		db.SetDB(nil)
	}
}

// setTestConfig 设置测试配置的辅助函数
func setTestConfig(t *testing.T, ctx context.Context, key, value string) {
	t.Helper()
	require.NoError(t, db.DB(ctx).Model(&model.SystemConfig{}).Where("key = ?", key).Update("value", value).Error)
}

func TestListOptionsFiltersSecretKeys(t *testing.T) {
	cleanup := setupOptionTestDB(t)
	defer cleanup()
	ctx := context.Background()

	options, err := listOptions(ctx)
	require.NoError(t, err)

	keys := make(map[string]string, len(options))
	for _, option := range options {
		keys[option.Key] = option.Value
	}

	// geoip_provider 应该出现在列表中
	assert.Equal(t, "ipinfo", keys["geoip_provider"])
	// 敏感配置（密码）应该被过滤掉
	assert.NotContains(t, keys, "uptime_kuma_password")
}

func TestUpdateOptionPersistsToSystemConfig(t *testing.T) {
	cleanup := setupOptionTestDB(t)
	defer cleanup()
	ctx := context.Background()

	err := updateOption(ctx, OpenFlareOption{
		Key:   model.ConfigKeyGeoIPProvider,
		Value: "mmdb",
	})
	require.NoError(t, err)

	// 验证配置已写入 SystemConfig
	config, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyGeoIPProvider)
	require.NoError(t, err)
	assert.Equal(t, "mmdb", config.Value)
}

func TestServerAddressOptionRespectsSiteOIDCRoutes(t *testing.T) {
	testdb.ForEachMigratedDB(t, func(t *testing.T, _ string, conn *gorm.DB) {
		ctx := t.Context()
		require.NoError(t, updateOption(ctx, OpenFlareOption{Key: model.ConfigKeyServerAddress, Value: "http://legacy.example.com"}))
		// A disabled route that still references an OIDC source must also protect server_address.
		require.NoError(t, conn.Create(&fixtures.ProxyRoute{
			SiteName: "disabled-oidc", OriginURL: "https://origin.example.com",
			Enabled: false, EnableHTTPS: true, SiteAuthTTLHours: 24,
			SiteOIDCSourceID: 7, SiteOIDCIssuer: "https://issuer.example.com",
			SiteOIDCSubjects: "[]", SiteOIDCEmails: "[]",
		}).Error)
		for _, invalid := range []string{
			"http://panel.example.com",
			"https://a.example.com,https://b.example.com",
			"https://panel.example.com:0",
			"https://panel.example.com:99999",
		} {
			err := updateOption(ctx, OpenFlareOption{Key: model.ConfigKeyServerAddress, Value: invalid})
			require.Error(t, err, "expected invalid %q to be rejected", invalid)
		}
		require.NoError(t, updateOption(ctx, OpenFlareOption{Key: model.ConfigKeyServerAddress, Value: "https://panel.example.com:9443/"}))
		cfg, err := settings.GetAdminSystemConfigByKey(ctx, model.ConfigKeyServerAddress)
		require.NoError(t, err)
		assert.Equal(t, "https://panel.example.com:9443", cfg.Value)
	})
}

func TestRequestDetailOptionsRequireAdminSettings(t *testing.T) {
	cleanup := setupOptionTestDB(t)
	defer cleanup()
	for _, key := range []string{model.ConfigKeyRequestDetailCaptureEnabled, model.ConfigKeyRequestDetailRetentionDays} {
		v := OpenFlareOption{Key: key, Value: "true"}
		require.Error(t, UpdateSafeBusinessOptions(t.Context(), []OpenFlareOption{v}))
		require.Error(t, updateOption(t.Context(), v))
	}
}

func TestUpdateRejectsUnknownOptionKey(t *testing.T) {
	cleanup := setupOptionTestDB(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, db.DB(ctx).Create(&model.SystemConfig{
		Key:        "unknown_edge_option",
		Value:      "initial",
		Type:       "business",
		Visibility: 0,
	}).Error)

	err := updateOption(ctx, OpenFlareOption{
		Key:   "unknown_edge_option",
		Value: "updated",
	})
	require.ErrorContains(t, err, "unknown option key")

	config, err := settings.GetSystemConfigByKey(ctx, "unknown_edge_option")
	require.NoError(t, err)
	assert.Equal(t, "initial", config.Value)
}

func TestLookupGeoIPDisabledProvider(t *testing.T) {
	cleanup := setupOptionTestDB(t)
	defer cleanup()
	ctx := context.Background()

	view, err := lookupGeoIP(ctx, "disabled", "8.8.8.8")
	require.NoError(t, err)
	assert.Equal(t, "disabled", view.Provider)
	assert.Equal(t, "8.8.8.8", view.IP)
}

func TestUpdatePoWPagePersistsAsBusinessOptionWhenMissing(t *testing.T) {
	cleanup := setupOptionTestDB(t)
	defer cleanup()
	ctx := context.Background()

	payload := `{"template":"classic","widget":"turnstile","html":"<main>{{host}}{{widget}}</main>"}`
	err := updateOption(ctx, OpenFlareOption{
		Key:   model.ConfigKeyPoWPage,
		Value: payload,
	})
	require.NoError(t, err)

	stored, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyPoWPage)
	require.NoError(t, err)
	assert.Equal(t, "business", stored.Type)
	assert.Equal(t, payload, stored.Value)

	options, err := listOptions(ctx)
	require.NoError(t, err)
	keys := make(map[string]string, len(options))
	for _, opt := range options {
		keys[opt.Key] = opt.Value
	}
	assert.Equal(t, payload, keys[model.ConfigKeyPoWPage])
}

func TestUpdateNetworkQualityEnabledValidationVisibilityAndEvent(t *testing.T) {
	cleanup := setupOptionTestDB(t)
	defer cleanup()
	ctx := context.Background()
	t.Cleanup(func() {
		_ = settings.InvalidateSystemConfigCache(context.Background(), model.ConfigKeyNetworkQualityEnabled)
	})

	var active atomic.Bool
	active.Store(true)
	defer active.Store(false)

	var eventCount atomic.Int32
	var lastEnabled atomic.Bool
	listener.OnNetworkQualityToggled(func(_ context.Context, ev listener.NetworkQualityToggled) {
		if !active.Load() {
			return
		}
		lastEnabled.Store(ev.Enabled)
		eventCount.Add(1)
	})

	err := updateOption(ctx, OpenFlareOption{
		Key:   model.ConfigKeyNetworkQualityEnabled,
		Value: "invalid",
	})
	require.Error(t, err)
	assert.Zero(t, eventCount.Load())

	err = updateOption(ctx, OpenFlareOption{
		Key:   model.ConfigKeyNetworkQualityEnabled,
		Value: "true",
	})
	require.NoError(t, err)
	assert.Equal(t, int32(1), eventCount.Load())
	assert.True(t, lastEnabled.Load())
	assert.True(t, settings.IsNetworkQualityEnabled(ctx))

	stored, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyNetworkQualityEnabled)
	require.NoError(t, err)
	assert.Equal(t, "business", stored.Type)
	assert.Equal(t, model.ConfigVisibilityVisible, stored.Visibility)

	visible, err := settings.ListVisibleSystemConfigs(ctx)
	require.NoError(t, err)
	foundVisible := false
	for _, cfg := range visible {
		if cfg.Key == model.ConfigKeyNetworkQualityEnabled && cfg.Value == "true" {
			foundVisible = true
			break
		}
	}
	assert.True(t, foundVisible, "network_quality_enabled should appear in visible system configs")

	err = updateOption(ctx, OpenFlareOption{
		Key:   model.ConfigKeyNetworkQualityEnabled,
		Value: "false",
	})
	require.NoError(t, err)
	assert.Equal(t, int32(2), eventCount.Load())
	assert.False(t, lastEnabled.Load())
	assert.False(t, settings.IsNetworkQualityEnabled(ctx))
}
