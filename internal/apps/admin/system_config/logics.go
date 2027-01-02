// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package system_config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"

	"github.com/Rain-kl/OpenFlare/internal/infra/task"

	"github.com/Rain-kl/OpenFlare/internal/apps/cap"
	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/websocket"
	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
	"github.com/Rain-kl/OpenFlare/internal/automationcontract"
	"github.com/Rain-kl/OpenFlare/internal/infra/objectstore"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/listener"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	mail "github.com/Rain-kl/OpenFlare/pkg/mail"
	"gorm.io/gorm"
)

// protectedConfigKeys 仅允许内部（迁移任务/bootstrap）写入的 key。
var protectedConfigKeys = map[string]bool{
	model.ConfigKeyLogDatabase:    true,
	model.ConfigKeyLogDBMigration: true,
}

func isProtectedConfigKey(key string) bool { return protectedConfigKeys[key] }

// CreateSystemConfigRequest 创建系统配置请求
type CreateSystemConfigRequest struct {
	Key         string `json:"key" binding:"required,max=64"`
	Value       string `json:"value" binding:"required"`
	Type        string `json:"type" binding:"required,oneof=system business"`
	Visibility  int    `json:"visibility" binding:"oneof=0 1"`
	Description string `json:"description" binding:"max=255"`
}

// UpdateSystemConfigRequest 更新系统配置请求
type UpdateSystemConfigRequest struct {
	Value       string `json:"value" binding:"required"`
	Visibility  *int   `json:"visibility" binding:"omitempty,oneof=0 1"`
	Description string `json:"description" binding:"max=255"`
}

// TestSMTPRequest 测试 SMTP 配置请求
type TestSMTPRequest struct {
	SMTPHost     string `json:"smtp_host" binding:"required,max=255"`
	SMTPPort     int    `json:"smtp_port" binding:"required"`
	SMTPUsername string `json:"smtp_username" binding:"required,max=255"`
	SMTPPassword string `json:"smtp_password" binding:"required,max=255"`
	To           string `json:"to" binding:"required,email"`
}

// TestSMTPResponse 测试 SMTP 配置响应
type TestSMTPResponse struct {
	Success bool   `json:"success"`
	Log     string `json:"log"`
	Error   string `json:"error"`
}

func isIntelligencePolicy(key string) bool {
	return key == model.ConfigKeyIntelligenceEngineEnabled || key == model.ConfigKeyRequestDetailCaptureEnabled || key == model.ConfigKeyRequestDetailRetentionDays
}

func createSystemConfig(ctx context.Context, req CreateSystemConfigRequest) error {
	if isProtectedConfigKey(req.Key) || isIntelligencePolicy(req.Key) {
		return badRequestError(protectedConfigKeyMessage)
	}

	exists, err := settings.SystemConfigExists(ctx, req.Key)
	if err != nil {
		logger.ErrorF(ctx, "[SystemConfig] Failed to check existence for key %q: %v", req.Key, err)
		return internalError(errSystemConfigCreateFailed)
	}
	if exists {
		return badRequestError(ConfigKeyExists)
	}

	config := model.SystemConfig{
		Key:         req.Key,
		Value:       req.Value,
		Type:        req.Type,
		Visibility:  req.Visibility,
		Description: req.Description,
	}
	if err := settings.CreateSystemConfig(ctx, &config); err != nil {
		logger.ErrorF(ctx, "[SystemConfig] Failed to create config %q: %v", req.Key, err)
		return internalError(errSystemConfigCreateFailed)
	}

	invalidateSystemConfigCaches(ctx, req.Key)
	if err := settings.InvalidateVisibleSystemConfigsCache(ctx); err != nil {
		logger.WarnF(ctx, "Failed to clear public configuration list cache: %v", err)
	}
	return nil
}

func listSystemConfigs(ctx context.Context, configType string) ([]model.SystemConfig, error) {
	configs, err := settings.ListAdminSystemConfigs(ctx, configType)
	if err != nil {
		logger.ErrorF(ctx, "[SystemConfig] Failed to list configs (type=%q): %v", configType, err)
		return nil, internalError(errSystemConfigListFailed)
	}
	for i := range configs {
		configs[i].Value = maskSensitiveConfig(configs[i].Key, configs[i].Value)
	}
	return configs, nil
}

func getSystemConfig(ctx context.Context, key string) (model.SystemConfig, error) {
	config, err := settings.GetAdminSystemConfigByKey(ctx, key)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return model.SystemConfig{}, notFoundError(SystemConfigNotFound)
		}
		logger.ErrorF(ctx, "[SystemConfig] Failed to get config %q: %v", key, err)
		return model.SystemConfig{}, internalError(errSystemConfigGetFailed)
	}
	config.Value = maskSensitiveConfig(config.Key, config.Value)
	return config, nil
}

func updateSystemConfig(ctx context.Context, key string, req UpdateSystemConfigRequest) error {
	if isProtectedConfigKey(key) {
		return badRequestError(protectedConfigKeyMessage)
	}
	if err := normalizeSystemConfigUpdate(key, &req); err != nil {
		return err
	}

	config, err := settings.GetAdminSystemConfigByKey(ctx, key)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return notFoundError(SystemConfigNotFound)
		}
		logger.ErrorF(ctx, "[SystemConfig] Failed to load config %q for update: %v", key, err)
		return internalError(errSystemConfigUpdateFailed)
	}

	var originalDriver objectstore.Driver
	if key == model.ConfigKeyStorageConfig {
		var currentCfg objectstore.Config
		if err := json.Unmarshal([]byte(config.Value), &currentCfg); err == nil {
			originalDriver = currentCfg.Driver
		}

		validatedVal, err := validateAndMergeStorageConfig(ctx, req.Value, config.Value)
		if err != nil {
			logger.WarnF(ctx, "[SystemConfig] Storage configuration validation failed: %v", err)
			return badRequestError(err.Error())
		}
		req.Value = validatedVal
	}

	if err := db.WithinTx(ctx, func(txCtx context.Context) error {
		if key == model.ConfigKeyServerAddress {
			locked, err := settings.LockSystemConfigByKey(txCtx, key)
			if err != nil {
				return err
			}
			config = locked
			hasOIDC, err := cpsite.HasSiteOIDCRoutes(txCtx)
			if err != nil {
				return err
			}
			if hasOIDC {
				origin, err := edgeconfig.SiteOIDCOrigin(req.Value)
				if err != nil {
					return badRequestError("site_oidc requires an HTTPS server_address without a path")
				}
				req.Value = origin
			}
		}
		updates := map[string]any{
			"description": req.Description,
		}
		if req.Visibility != nil {
			updates["visibility"] = *req.Visibility
			config.Visibility = *req.Visibility
		}
		if key != model.ConfigKeySMTPPassword || req.Value != maskedConfigValue {
			updates["value"] = req.Value
			config.Value = req.Value
		}
		if err := settings.UpdateSystemConfigFields(txCtx, &config, updates); err != nil {
			return err
		}
		resolveStorageMigrationTasksOnDirectDriverUpdate(txCtx, key, originalDriver, req.Value)
		return nil
	}); err != nil {
		var apiErr *apiError
		if errors.As(err, &apiErr) {
			return err
		}
		logger.ErrorF(ctx, "[SystemConfig] Failed to persist config %q update: %v", key, err)
		return internalError(errSystemConfigUpdateFailed)
	}

	invalidateCachesAfterConfigUpdate(ctx, key)
	if key == model.ConfigKeyNetworkQualityEnabled {
		listener.EmitNetworkQualityToggled(ctx, listener.NetworkQualityToggled{
			Enabled: req.Value == "true",
		})
	}
	if key == model.ConfigKeyOFCPolicy {
		websocket.NotifyAgentConfigChanged(ctx)
	}
	return nil
}

func isBooleanConfigValue(value string) bool {
	return value == "true" || value == "false"
}

func normalizeSystemConfigUpdate(key string, req *UpdateSystemConfigRequest) error {
	switch key {
	case model.ConfigKeyIntelligenceEngineEnabled, model.ConfigKeyRequestDetailCaptureEnabled, model.ConfigKeyRequestDetailRetentionDays:
		if key != model.ConfigKeyRequestDetailRetentionDays && !isBooleanConfigValue(req.Value) {
			return badRequestError(key + " must be true or false")
		}
		if key == model.ConfigKeyRequestDetailRetentionDays && settings.RequestDetailDays(req.Value) == 0 {
			return badRequestError("request_detail_retention_days must be an integer from 1 to 30")
		}
		visibility := model.ConfigVisibilityHidden
		req.Visibility = &visibility
	case model.ConfigKeyOFCPolicy:
		var policy cpnode.OFCPolicy
		if err := json.Unmarshal([]byte(req.Value), &policy); err != nil {
			return badRequestError("invalidOFCCachePolicy")
		}
		encoded, err := json.Marshal(policy)
		if err != nil {
			return badRequestError("invalidOFCCachePolicy")
		}
		req.Value = string(encoded)
		visibility := model.ConfigVisibilityHidden
		req.Visibility = &visibility
	case model.ConfigKeyAutomationPublicURL:
		if req.Value == "disabled" {
			req.Value = ""
			return nil
		}
		origin, err := automationcontract.HTTPOrigin(req.Value)
		if err != nil {
			return badRequestError(errAutomationOrigin)
		}
		req.Value = origin
	case model.ConfigKeyNetworkQualityEnabled:
		req.Value = strings.TrimSpace(req.Value)
		if !isBooleanConfigValue(req.Value) {
			return badRequestError("network_quality_enabled must be true or false")
		}
	}
	return nil
}

func testSMTPConfig(ctx context.Context, req TestSMTPRequest) TestSMTPResponse {
	password := req.SMTPPassword
	if password == maskedConfigValue {
		sc, err := settings.GetSystemConfigByKey(ctx, model.ConfigKeySMTPPassword)
		if err == nil {
			password = sc.Value
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.WarnF(ctx, "[SystemConfig] Failed to read saved SMTP password for test: %v", err)
		}
	}

	cfg := mail.Config{
		Host:     req.SMTPHost,
		Port:     req.SMTPPort,
		Username: req.SMTPUsername,
		Password: password,
	}

	const subject = "OpenFlare SMTP Test Mail"
	const body = `<h3>SMTP Mail Connection Test</h3>
<p>If you received this message, your SMTP configuration is correct and mail sending is working properly.</p>
<p>Sent from OpenFlare.</p>`

	logs, err := mail.SendMailWithLog(ctx, cfg, req.To, subject, body)
	resp := TestSMTPResponse{
		Success: err == nil,
		Log:     logs,
	}
	if err != nil {
		resp.Error = err.Error()
	}
	return resp
}

func resolveStorageMigrationTasksOnDirectDriverUpdate(
	ctx context.Context,
	key string,
	originalDriver objectstore.Driver,
	newValue string,
) {
	if key != model.ConfigKeyStorageConfig || originalDriver == "" {
		return
	}

	var newCfg objectstore.Config
	if err := json.Unmarshal([]byte(newValue), &newCfg); err != nil {
		return
	}
	if newCfg.Driver != originalDriver {
		return
	}

	if err := task.MarkFailedTaskExecutionsSucceeded(
		ctx,
		"storage:migrate",
		"Storage configuration updated directly; failed migration task marked as resolved",
		time.Now(),
	); err != nil {
		logger.ErrorF(ctx, "Failed to automatically update migration task status: %v", err)
	}
}

func invalidateSystemConfigCaches(ctx context.Context, key string) {
	if err := settings.InvalidateSystemConfigCache(ctx, key); err != nil {
		logger.WarnF(ctx, "Failed to clear system configuration cache: %v", err)
	}
	if cap.IsRuntimeConfigKey(key) {
		cap.InvalidateRuntimeSettings()
	}
}

func invalidateCachesAfterConfigUpdate(ctx context.Context, key string) {
	invalidateSystemConfigCaches(ctx, key)

	if key == model.ConfigKeyStorageConfig {
		upload.ResetAccessCaches()
		upload.PublishAccessCacheInvalidation(ctx)
		objectstore.ResetCache()
		objectstore.PublishCacheInvalidation(ctx)
	}
	if key == model.ConfigKeyFileAccessWhitelist {
		upload.ResetAccessCaches()
		upload.PublishAccessCacheInvalidation(ctx)
	}

	if err := settings.InvalidateVisibleSystemConfigsCache(ctx); err != nil {
		logger.WarnF(ctx, "Failed to clear public configuration list cache: %v", err)
	}
}

func maskSensitiveConfig(key, value string) string {
	if value == "" {
		return value
	}
	switch key {
	case model.ConfigKeySMTPPassword:
		return maskedConfigValue
	case model.ConfigKeyStorageConfig:
		var cfg objectstore.Config
		if err := json.Unmarshal([]byte(value), &cfg); err == nil {
			masked := objectstore.MaskSecrets(cfg)
			if val, err := json.Marshal(masked); err == nil {
				return string(val)
			}
		}
	}
	return value
}

// validateAndMergeStorageConfig parses, merges unmasked secrets, validates parameter values,
// and tests connectivity of the new storage configuration.
func validateAndMergeStorageConfig(ctx context.Context, value string, currentConfig string) (string, error) {
	var currentCfg objectstore.Config
	if err := json.Unmarshal([]byte(currentConfig), &currentCfg); err != nil {
		return "", fmt.Errorf("failed to parse current storage configuration: %w", err)
	}

	var newCfg objectstore.Config
	if err := json.Unmarshal([]byte(value), &newCfg); err != nil {
		return "", fmt.Errorf("failed to parse target storage configuration: %w", err)
	}

	// 合并被掩码屏蔽的敏感信息，获取完整的真实配置
	targetCfg := objectstore.MergeMaskedSecrets(newCfg, currentCfg)
	if err := validateMergedStorageConfig(ctx, currentCfg, newCfg, targetCfg); err != nil {
		return "", err
	}

	// 序列化为最终保存的真实明文配置，防止保存屏蔽的 ****** 字符
	unmaskedVal, err := json.Marshal(targetCfg)
	if err != nil {
		return "", fmt.Errorf("failed to serialize storage configuration: %w", err)
	}

	return string(unmaskedVal), nil
}

func validateMergedStorageConfig(ctx context.Context, currentCfg, newCfg, targetCfg objectstore.Config) error {
	if newCfg.Driver != "" && newCfg.Driver != currentCfg.Driver {
		uploadCount, err := upload.CountActiveUploads(ctx)
		if err != nil {
			return fmt.Errorf("failed to check existing files: %w", err)
		}
		if uploadCount > 0 {
			return errors.New(StorageDriverSwitchRequiresMigration)
		}
		if err := validateDriverConfig(targetCfg, newCfg.Driver); err != nil {
			return fmt.Errorf("failed to validate target storage parameters: %w", err)
		}
		pendingCfg := targetCfg
		pendingCfg.Driver = newCfg.Driver
		return testStorageBackend(ctx, pendingCfg, newCfg.Driver)
	}

	if err := objectstore.ValidateConfig(targetCfg); err != nil {
		return fmt.Errorf("failed to validate storage parameters: %w", err)
	}
	return testStorageBackend(ctx, targetCfg, targetCfg.Driver)
}

func validateDriverConfig(cfg objectstore.Config, driver objectstore.Driver) error {
	cfg.Driver = driver
	return objectstore.ValidateConfig(cfg)
}

func testStorageBackend(ctx context.Context, cfg objectstore.Config, driver objectstore.Driver) error {
	testBackend, err := objectstore.NewBackend(ctx, cfg, driver)
	if err != nil {
		return fmt.Errorf("failed to initialize test storage instance: %w", err)
	}
	if err := testBackend.Test(ctx); err != nil {
		return fmt.Errorf("storage connectivity test failed: %w", err)
	}
	return nil
}
