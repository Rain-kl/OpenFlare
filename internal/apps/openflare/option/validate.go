// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package option

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/geoip"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"gorm.io/gorm"
)

const (
	optionValueTrue      = "true"
	maxPagesPackageSizeM = 2048
)

// protectedConfigKeyMessage 命中受保护 key 时返回给管理员的业务错误文案。
const protectedConfigKeyMessage = "this configuration is managed by system tasks and cannot be changed manually"

// protectedConfigKeys 仅允许内部（迁移任务/bootstrap）写入的 key。
var protectedConfigKeys = map[string]bool{
	model.ConfigKeyLogDatabase:    true,
	model.ConfigKeyLogDBMigration: true,
}

func isProtectedConfigKey(key string) bool { return protectedConfigKeys[key] }

var extraAllowedOptionKeys = map[string]bool{
	model.ConfigKeyServerAddress:              true,
	model.ConfigKeyUptimeKumaPassword:         true,
	model.ConfigKeyLogRetentionDaysPostgres:   true,
	model.ConfigKeyLogRetentionDaysSQLite:     true,
	model.ConfigKeyLogRetentionDaysClickHouse: true,
}

func isAllowedOptionKey(key string) bool {
	return safeBusinessOptionKeys[key] || extraAllowedOptionKeys[key]
}

func buildOptionValidationState(ctx context.Context, options []OpenFlareOption) (map[string]string, error) {
	configs, err := settings.ListAdminSystemConfigs(ctx, "business")
	if err != nil {
		return nil, err
	}
	state := make(map[string]string, len(configs)+len(options))
	for _, config := range configs {
		state[config.Key] = config.Value
	}
	for _, option := range options {
		state[option.Key] = option.Value
	}
	return state, nil
}

func validateOptionWithState(ctx context.Context, option OpenFlareOption, state map[string]string) error {
	validators := []func() error{
		func() error { return validateEdgeOption(option.Key, option.Value) },
		func() error { return validateGeoIPOption(option.Key, option.Value) },
		func() error { return validateLogRetentionOption(option.Key, option.Value) },
		func() error { return validateAgentOption(option.Key, option.Value) },
		func() error { return validatePagesOption(option.Key, option.Value) },
		func() error { return validateNetworkQualityOption(option.Key, option.Value) },
	}
	for _, check := range validators {
		if err := check(); err != nil {
			return badRequestWrap(err)
		}
	}
	return validateUptimeKumaOption(ctx, option.Key, option.Value, state)
}

func validatePositiveIntegerOption(key, value string) error {
	intValue, err := strconv.Atoi(value)
	if err != nil || intValue <= 0 {
		return fmt.Errorf("%s must be an integer greater than 0", key)
	}
	return nil
}

func validateNonNegativeIntegerOption(key, value string) error {
	intValue, err := strconv.Atoi(value)
	if err != nil || intValue < 0 {
		return fmt.Errorf("%s must be a nonnegative integer", key)
	}
	return nil
}

func validateBooleanOption(key, value string) error {
	switch value {
	case optionValueTrue, "false":
		return nil
	default:
		return fmt.Errorf("%s must be true or false", key)
	}
}

func validateGeoIPOption(key, value string) error {
	if key != model.ConfigKeyGeoIPProvider {
		return nil
	}
	if geoip.IsValidProvider(value) {
		return nil
	}
	return fmt.Errorf("%s must be disabled, mmdb, ip-api, geojs, ipinfo, internetdata or ip2location", key)
}

func validateLogRetentionOption(key, value string) error {
	switch key {
	case model.ConfigKeyLogRetentionDaysPostgres, model.ConfigKeyLogRetentionDaysSQLite, model.ConfigKeyLogRetentionDaysClickHouse:
		intValue, err := strconv.Atoi(value)
		if err != nil || intValue < 1 {
			return fmt.Errorf("%s must be a whole number of days greater than or equal to 1", key)
		}
	}
	return nil
}

func validateAgentOption(key, value string) error {
	if key == model.ConfigKeyAgentWebsocketUpgradeEnabled {
		return validateBooleanOption(key, strings.TrimSpace(value))
	}
	return nil
}

func validateNetworkQualityOption(key, value string) error {
	if key == model.ConfigKeyNetworkQualityEnabled {
		return validateBooleanOption(key, strings.TrimSpace(value))
	}
	return nil
}

func validatePagesOption(key, value string) error {
	trimmed := strings.TrimSpace(value)
	switch key {
	case model.ConfigKeyPagesMaxPackageSizeMB:
		intValue, err := strconv.Atoi(trimmed)
		if err != nil || intValue < 1 || intValue > maxPagesPackageSizeM {
			return fmt.Errorf("%s must be an integer between 1 and %d (MiB)", key, maxPagesPackageSizeM)
		}
	case model.ConfigKeyPagesMaxHistoryCount:
		intValue, err := strconv.Atoi(trimmed)
		if err != nil || intValue < 0 {
			return fmt.Errorf("%s must be a nonnegative integer (0 means unlimited)", key)
		}
	}
	return nil
}

func validateUptimeKumaOption(ctx context.Context, key, value string, state map[string]string) error {
	trimmed := strings.TrimSpace(value)
	switch key {
	case model.ConfigKeyUptimeKumaEnabled:
		return validateUptimeKumaEnabled(ctx, key, trimmed, state)
	case model.ConfigKeyUptimeKumaUsername:
		return validateUptimeKumaUsername(trimmed, state)
	case model.ConfigKeyUptimeKumaURL:
		return validateUptimeKumaURL(trimmed)
	case model.ConfigKeyUptimeKumaMonitorScope:
		return validateUptimeKumaMonitorScope(trimmed)
	case model.ConfigKeyUptimeKumaSyncInterval, model.ConfigKeyUptimeKumaInterval, model.ConfigKeyUptimeKumaRetryInterval, model.ConfigKeyUptimeKumaTimeout:
		return badRequestWrap(validatePositiveIntegerOption(key, trimmed))
	case model.ConfigKeyUptimeKumaRetry:
		return badRequestWrap(validateNonNegativeIntegerOption(key, trimmed))
	}
	return nil
}

func validateUptimeKumaEnabled(ctx context.Context, key, trimmed string, state map[string]string) error {
	if err := validateBooleanOption(key, trimmed); err != nil {
		return badRequestWrap(err)
	}
	if trimmed != optionValueTrue {
		return nil
	}
	if strings.TrimSpace(state[model.ConfigKeyUptimeKumaURL]) == "" {
		return badRequestError("uptime Kuma address is required when the integration is enabled")
	}
	if strings.TrimSpace(state[model.ConfigKeyUptimeKumaUsername]) == "" {
		return badRequestError("uptime Kuma username is required when the integration is enabled")
	}
	if strings.TrimSpace(state[model.ConfigKeyUptimeKumaPassword]) == "" {
		existingPwd, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeyUptimeKumaPassword)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if strings.TrimSpace(existingPwd.Value) == "" {
			return badRequestError("uptime Kuma password is required when the integration is enabled")
		}
	}
	return nil
}

func validateUptimeKumaUsername(trimmed string, state map[string]string) error {
	if trimmed == "" && state[model.ConfigKeyUptimeKumaEnabled] == optionValueTrue {
		return badRequestError("uptime Kuma username is required when the integration is enabled")
	}
	return nil
}

func validateUptimeKumaURL(trimmed string) error {
	if trimmed != "" && !strings.HasPrefix(trimmed, "http://") && !strings.HasPrefix(trimmed, "https://") {
		return badRequestError("uptime Kuma address must start with http:// or https://")
	}
	return nil
}

func validateUptimeKumaMonitorScope(trimmed string) error {
	if trimmed != "all" && trimmed != "selected" {
		return badRequestError("monitor scope must be all or selected sites")
	}
	return nil
}

func validateOptions(ctx context.Context, options []OpenFlareOption) error {
	if len(options) == 0 {
		return badRequestError(errInvalidParams)
	}

	state, err := buildOptionValidationState(ctx, options)
	if err != nil {
		return err
	}
	for _, option := range options {
		if strings.TrimSpace(option.Key) == "" {
			return badRequestError(errInvalidParams)
		}
		if isProtectedConfigKey(option.Key) {
			return badRequestError(protectedConfigKeyMessage)
		}
		if !isAllowedOptionKey(option.Key) {
			return badRequestError(fmt.Sprintf("unknown option key: %s", option.Key))
		}
		if err := validateOptionWithState(ctx, option, state); err != nil {
			return err
		}
	}
	return nil
}
