// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package option

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/platform/buildinfo"

	pkggeoip "github.com/Rain-kl/OpenFlare/pkg/geoip"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

type publicAuthSourceView struct {
	ID           uint64 `json:"id"`
	Name         string `json:"name"`
	Type         string `json:"type"`
	DisplayName  string `json:"display_name"`
	AuthorizeURL string `json:"authorize_url"`
	IconURL      string `json:"icon_url"`
}

type statusView struct {
	Version                 string                 `json:"version"`
	StartTime               int64                  `json:"start_time"`
	EmailVerification       bool                   `json:"email_verification"`
	ServerAddress           string                 `json:"server_address"`
	PasswordRegisterEnabled bool                   `json:"password_register_enabled"`
	CapLoginEnabled         bool                   `json:"cap_login_enabled"`
	AuthSources             []publicAuthSourceView `json:"auth_sources"`
}

type geoIPLookupRequest struct {
	Provider string `json:"provider"`
	IP       string `json:"ip"`
}

type geoIPLookupView struct {
	Provider  string   `json:"provider"`
	IP        string   `json:"ip"`
	ISOCode   string   `json:"iso_code"`
	Name      string   `json:"name"`
	Latitude  *float64 `json:"latitude,omitempty"`
	Longitude *float64 `json:"longitude,omitempty"`
}

type optionBatchPayload struct {
	Options []OpenFlareOption `json:"options"`
}

func listOptions(ctx context.Context) ([]OpenFlareOption, error) {
	configs, err := settings.ListAdminSystemConfigs(ctx, "business")
	if err != nil {
		return nil, err
	}

	options := make([]OpenFlareOption, 0, len(configs))
	for _, config := range configs {
		if config.Visibility == model.ConfigVisibilityHidden && isSecretConfigKey(config.Key) {
			continue
		}
		options = append(options, OpenFlareOption{
			Key:   config.Key,
			Value: config.Value,
		})
	}
	return options, nil
}

func updateOption(ctx context.Context, option OpenFlareOption) error {
	return updateOptions(ctx, []OpenFlareOption{option})
}

func updateOptionsBatch(ctx context.Context, payload optionBatchPayload) error {
	if len(payload.Options) == 0 {
		return badRequestError(errInvalidParams)
	}
	return updateOptions(ctx, payload.Options)
}

func updateOptions(ctx context.Context, options []OpenFlareOption) error {
	if err := validateOptions(ctx, options); err != nil {
		return err
	}

	var networkQualityToggled *bool
	refreshGeoIP := false
	updatedKeys := make([]string, 0, len(options))
	if err := db.WithinTx(ctx, func(txCtx context.Context) error {
		for _, opt := range options {
			value := opt.Value
			if opt.Key == model.ConfigKeyNetworkQualityEnabled {
				value = strings.TrimSpace(value)
				enabled := value == "true"
				networkQualityToggled = &enabled
			}
			if opt.Key == model.ConfigKeyServerAddress {
				if err := saveServerAddressOption(txCtx, value); err != nil {
					return err
				}
				updatedKeys = append(updatedKeys, opt.Key)
				continue
			}
			if err := settings.SaveOrUpdateBusinessSystemConfigInTx(txCtx, opt.Key, value); err != nil {
				return fmt.Errorf("failed to update config %s: %w", opt.Key, err)
			}
			updatedKeys = append(updatedKeys, opt.Key)
			if opt.Key == model.ConfigKeyGeoIPProvider {
				refreshGeoIP = true
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, key := range updatedKeys {
		if err := settings.InvalidateSystemConfigCache(ctx, key); err != nil {
			logger.WarnF(ctx, "[Option] invalidate config cache %s failed: %v", key, err)
		}
	}
	if refreshGeoIP {
		if err := geoip.RefreshRuntimeProvider(ctx); err != nil {
			return err
		}
	}

	if networkQualityToggled != nil {
		if err := settings.InvalidateVisibleSystemConfigsCache(ctx); err != nil {
			logger.WarnF(ctx, "[Option] invalidate visible config cache failed: %v", err)
		}
		listener.EmitNetworkQualityToggled(ctx, listener.NetworkQualityToggled{
			Enabled: *networkQualityToggled,
		})
	}

	return nil
}

func saveServerAddressOption(txCtx context.Context, value string) error {
	existing, err := settings.LockSystemConfigByKey(txCtx, model.ConfigKeyServerAddress)
	exists := err == nil
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("failed to lock config %s: %w", model.ConfigKeyServerAddress, err)
	}
	hasOIDC, err := cpsite.HasSiteOIDCRoutes(txCtx)
	if err != nil {
		return err
	}
	if hasOIDC {
		origin, err := edgeconfig.SiteOIDCOrigin(value)
		if err != nil {
			return badRequestError("site_oidc requires an HTTPS server_address without a path")
		}
		value = origin
	}
	if !exists {
		return settings.CreateSystemConfig(txCtx, &model.SystemConfig{
			Key:        model.ConfigKeyServerAddress,
			Value:      value,
			Type:       "business",
			Visibility: model.ConfigVisibilityHidden,
		})
	}
	return settings.UpdateSystemConfigFields(txCtx, &existing, map[string]any{"value": value})
}

func readOptionalBoolConfig(ctx context.Context, key string) bool {
	val, err := settings.GetBoolByKey(ctx, key)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		logger.WarnF(ctx, "[Option] read bool config %s failed: %v", key, err)
	}
	return val
}

func readOptionalStringConfig(ctx context.Context, key string) string {
	cfg, err := settings.GetSystemConfigByKey(ctx, key)
	if err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.WarnF(ctx, "[Option] read config %s failed: %v", key, err)
		}
		return ""
	}
	return cfg.Value
}

func getStatus(ctx context.Context, baseAPIPath string) *statusView {
	authSources, err := publicAuthSources(ctx, baseAPIPath)
	if err != nil {
		logger.WarnF(ctx, "[Option] load public auth sources failed: %v", err)
		authSources = []publicAuthSourceView{}
	}

	return &statusView{
		Version:                 buildinfo.Version,
		StartTime:               startTime,
		EmailVerification:       readOptionalBoolConfig(ctx, model.ConfigKeyEmailLoginVerificationEnabled),
		ServerAddress:           readOptionalStringConfig(ctx, model.ConfigKeyServerAddress),
		PasswordRegisterEnabled: readOptionalBoolConfig(ctx, model.ConfigKeyPasswordRegisterEnabled),
		CapLoginEnabled:         readOptionalBoolConfig(ctx, model.ConfigKeyCapLoginEnabled),
		AuthSources:             authSources,
	}
}

func publicAuthSources(ctx context.Context, baseAPIPath string) ([]publicAuthSourceView, error) {
	sources, err := identity.GetActiveAuthSources(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]publicAuthSourceView, 0, len(sources))
	base := strings.TrimRight(baseAPIPath, "/")
	for _, source := range sources {
		result = append(result, publicAuthSourceView{
			ID:           source.ID,
			Name:         source.Name,
			Type:         source.Type,
			DisplayName:  source.DisplayName,
			AuthorizeURL: fmt.Sprintf("%s/oauth/%s/authorize", base, source.Name),
			IconURL:      source.IconURL,
		})
	}
	return result, nil
}

func lookupGeoIP(_ context.Context, provider, rawIP string) (*geoIPLookupView, error) {
	trimmedProvider := strings.TrimSpace(provider)
	if !pkggeoip.IsValidProvider(trimmedProvider) {
		return nil, badRequestError(errGeoIPProvider)
	}
	trimmedIP := strings.TrimSpace(rawIP)
	if trimmedIP == "" {
		return nil, badRequestError(errGeoIPIPEmpty)
	}
	if net.ParseIP(trimmedIP) == nil {
		return nil, badRequestError(errGeoIPIPInvalid)
	}

	view, err := geoip.Lookup(trimmedProvider, trimmedIP)
	if err != nil {
		return nil, err
	}
	return &geoIPLookupView{
		Provider:  view.Provider,
		IP:        view.IP,
		ISOCode:   view.ISOCode,
		Name:      view.Name,
		Latitude:  view.Latitude,
		Longitude: view.Longitude,
	}, nil
}

// GeoIPLookupView describes a resolved GeoIP lookup result.
type GeoIPLookupView = geoIPLookupView

var safeBusinessOptionKeys = map[string]bool{
	model.ConfigKeyEdgeTrustedProxyCIDRs:         true,
	model.ConfigKeyEdgeDefaultLimitConnPerServer: true,
	model.ConfigKeyEdgeDefaultLimitConnPerIP:     true,
	model.ConfigKeyEdgeDefaultLimitRate:          true,
	model.ConfigKeyEdgeDefaultLimitReqPerIP:      true,
	model.ConfigKeyOriginErrorPageEnabled:        true,
	model.ConfigKeyOriginErrorPageStatusCodes:    true,
	model.ConfigKeyOriginErrorPageHTML:           true,
	model.ConfigKeyOriginErrorPageGetOnly:        true,
	model.ConfigKeyWAFBlockPageEnabled:           true,
	model.ConfigKeyWAFBlockPageHTML:              true,
	model.ConfigKeyPoWPage:                       true,
	model.ConfigKeySiteAuthHTML:                  true,
	model.ConfigKeySWOfflineEnabled:              true,
	model.ConfigKeySWOfflineHTML:                 true,
	model.ConfigKeySWOfflineDomains:              true,
	model.ConfigKeyAgentHeartbeatInterval:        true,
	model.ConfigKeyAgentWebsocketUpgradeEnabled:  true,
	model.ConfigKeyNodeOfflineThreshold:          true,
	model.ConfigKeyAgentUpdateRepo:               true,
	model.ConfigKeyGeoIPProvider:                 true,
	model.ConfigKeyPagesMaxPackageSizeMB:         true,
	model.ConfigKeyPagesMaxHistoryCount:          true,
	model.ConfigKeyTunnelUpdateRepo:              true,
	model.ConfigKeyTunnelHeartbeatInterval:       true,
	model.ConfigKeyTunnelLeaseTTLSeconds:         true,
	model.ConfigKeyTunnelDefaultHARelays:         true,
	model.ConfigKeyOFCPolicy:                     true,
	model.ConfigKeyMetricRetentionDays:           true,
	model.ConfigKeyNetworkQualityEnabled:         true,
	model.ConfigKeyNetIntelGeoIPSource:           true,
	model.ConfigKeyNetIntelCAIDAEnabled:          true,
	model.ConfigKeyNetIntelAutoProbeEnabled:      true,
	model.ConfigKeyMaxAPIKeysPerUser:             true,
	model.ConfigKeyUptimeKumaEnabled:             true,
	model.ConfigKeyUptimeKumaURL:                 true,
	model.ConfigKeyUptimeKumaUsername:            true,
	model.ConfigKeyUptimeKumaMonitorScope:        true,
	model.ConfigKeyUptimeKumaSelectedSites:       true,
	model.ConfigKeyUptimeKumaSyncInterval:        true,
	model.ConfigKeyUptimeKumaInterval:            true,
	model.ConfigKeyUptimeKumaRetry:               true,
	model.ConfigKeyUptimeKumaRetryInterval:       true,
	model.ConfigKeyUptimeKumaTimeout:             true,
}

// ListSafeBusinessOptions returns allowlisted non-secret OpenFlare business options.
func ListSafeBusinessOptions(ctx context.Context) ([]OpenFlareOption, error) {
	all, err := listOptions(ctx)
	if err != nil {
		return nil, err
	}
	filtered := make([]OpenFlareOption, 0, len(all))
	for _, item := range all {
		if safeBusinessOptionKeys[item.Key] {
			filtered = append(filtered, item)
		}
	}
	return filtered, nil
}

// UpdateSafeBusinessOptions validates and persists allowlisted non-secret business options.
func UpdateSafeBusinessOptions(ctx context.Context, options []OpenFlareOption) error {
	if len(options) == 0 {
		return badRequestError(errInvalidParams)
	}
	for _, item := range options {
		if !safeBusinessOptionKeys[item.Key] {
			return badRequestError(fmt.Sprintf("option %q is not permitted via automation", item.Key))
		}
	}
	return updateOptions(ctx, options)
}

// LookupGeoIP queries the configured GeoIP database for one IP address.
func LookupGeoIP(ctx context.Context, provider, rawIP string) (*GeoIPLookupView, error) {
	return lookupGeoIP(ctx, provider, rawIP)
}

// isSecretConfigKey 判断 SystemConfig 的 key 是否为敏感配置
func isSecretConfigKey(key string) bool {
	return strings.Contains(key, "token") ||
		strings.Contains(key, "secret") ||
		strings.Contains(key, "password")
}
