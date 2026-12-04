// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package option

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/model"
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
	Options []model.OpenFlareOption `json:"options"`
}

func listOptions(ctx context.Context) ([]model.OpenFlareOption, error) {
	configs, err := settings.ListAdminSystemConfigs(ctx, "business")
	if err != nil {
		return nil, err
	}

	options := make([]model.OpenFlareOption, 0, len(configs))
	for _, config := range configs {
		if config.Visibility == model.ConfigVisibilityHidden && isSecretConfigKey(config.Key) {
			continue
		}
		options = append(options, model.OpenFlareOption{
			Key:   config.Key,
			Value: config.Value,
		})
	}
	return options, nil
}

func updateOption(ctx context.Context, option model.OpenFlareOption) error {
	return updateOptions(ctx, []model.OpenFlareOption{option})
}

func updateOptionsBatch(ctx context.Context, payload optionBatchPayload) error {
	if len(payload.Options) == 0 {
		return badRequestError(errInvalidParams)
	}
	return updateOptions(ctx, payload.Options)
}

func updateOptions(ctx context.Context, options []model.OpenFlareOption) error {
	if err := validateOptions(ctx, options); err != nil {
		return err
	}

	var networkQualityToggled *bool
	for _, opt := range options {
		value := opt.Value
		if opt.Key == model.ConfigKeyNetworkQualityEnabled {
			value = strings.TrimSpace(value)
			enabled := value == "true"
			networkQualityToggled = &enabled
		}
		if err := settings.SaveOrUpdateBusinessSystemConfig(ctx, opt.Key, value); err != nil {
			return fmt.Errorf("failed to update config %s: %w", opt.Key, err)
		}
		if opt.Key == model.ConfigKeyGeoIPProvider {
			if err := geoip.RefreshRuntimeProvider(ctx); err != nil {
				return err
			}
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
		StartTime:               model.StartTime,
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

// isSecretConfigKey 判断 SystemConfig 的 key 是否为敏感配置
func isSecretConfigKey(key string) bool {
	return strings.Contains(key, "token") ||
		strings.Contains(key, "secret") ||
		strings.Contains(key, "password")
}
