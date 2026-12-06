// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package system_config 提供系统配置管理功能
package system_config

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// 系统配置错误消息常量
const (
	SystemConfigNotFound                 = "System configuration was not found"
	ConfigKeyExists                      = "configuration key already exists"
	StorageDriverSwitchRequiresMigration = "existing files were found; use the storage migration task to switch storage backends"

	maskedConfigValue         = "******"
	errAutomationOrigin       = "enter an HTTP or HTTPS origin without a path, query, or credentials"
	protectedConfigKeyMessage = "this configuration is managed by system tasks and cannot be changed manually"

	errSystemConfigInvalidParams = "invalid request parameters"
	errSystemConfigCreateFailed  = "Failed to create system configuration"
	errSystemConfigListFailed    = "Failed to list system configurations"
	errSystemConfigGetFailed     = "Failed to get system configuration"
	errSystemConfigUpdateFailed  = "Failed to update system configuration"
	errSystemConfigInternal      = "Internal server error"
)

type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string { return e.message }

func badRequestError(msg string) error {
	return &apiError{status: http.StatusBadRequest, message: msg}
}

func notFoundError(msg string) error {
	return &apiError{status: http.StatusNotFound, message: msg}
}

func internalError(msg string) error {
	return &apiError{status: http.StatusInternalServerError, message: msg}
}

func abortSystemConfigError(c *gin.Context, err error) {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		response.AbortWithError(c, apiErr.status, apiErr.message)
		return
	}
	response.AbortInternal(c, errSystemConfigInternal)
}
