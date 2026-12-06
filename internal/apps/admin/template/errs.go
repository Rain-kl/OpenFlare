// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package template 提供模板管理功能
package template

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

// 模板管理相关错误消息
const (
	TemplateNotFound           = "Template was not found"
	TemplateKeyExists          = "template identifier already exists"
	SystemTemplateCannotDelete = "built-in templates cannot be deleted"

	errTemplateInvalidParams = "invalid request parameters"
	errTemplateCreateFailed  = "failed to create template"
	errTemplateListFailed    = "failed to list templates"
	errTemplateGetFailed     = "failed to get template"
	errTemplateUpdateFailed  = "failed to update template"
	errTemplateDeleteFailed  = "failed to delete template"
	errTemplateInternal      = "Internal server error"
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

func abortTemplateError(c *gin.Context, err error) {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		response.AbortWithError(c, apiErr.status, apiErr.message)
		return
	}
	response.AbortInternal(c, errTemplateInternal)
}
