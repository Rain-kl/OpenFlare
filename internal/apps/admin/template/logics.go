// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package template

import (
	"context"
	"errors"

	"github.com/Rain-kl/OpenFlare/internal/apps/admin/template/internal/store"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"gorm.io/gorm"
)

// CreateTemplateRequest 创建模板请求
type CreateTemplateRequest struct {
	Key         string `json:"key" binding:"required,max=80"`
	Name        string `json:"name" binding:"required,max=100"`
	Type        string `json:"type" binding:"required,max=20"`
	Subject     string `json:"subject" binding:"max=255"`
	Content     string `json:"content" binding:"required"`
	Description string `json:"description" binding:"max=255"`
}

// UpdateTemplateRequest 更新模板请求
type UpdateTemplateRequest struct {
	Name        string `json:"name" binding:"required,max=100"`
	Type        string `json:"type" binding:"required,max=20"`
	Subject     string `json:"subject" binding:"max=255"`
	Content     string `json:"content" binding:"required"`
	Description string `json:"description" binding:"max=255"`
}

func mapTemplateRepoError(ctx context.Context, action string, err error, fallbackMsg string) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return notFoundError(TemplateNotFound)
	}
	logger.ErrorF(ctx, "[Template] %s failed: %v", action, err)
	return internalError(fallbackMsg)
}

func createTemplate(ctx context.Context, req CreateTemplateRequest) (model.Template, error) {
	exists, err := store.TemplateExistsByKey(ctx, req.Key)
	if err != nil {
		logger.ErrorF(ctx, "[Template] Failed to check existence for key %q: %v", req.Key, err)
		return model.Template{}, internalError(errTemplateCreateFailed)
	}
	if exists {
		return model.Template{}, badRequestError(TemplateKeyExists)
	}

	tmpl := model.Template{
		Key:         req.Key,
		Name:        req.Name,
		Type:        req.Type,
		Subject:     req.Subject,
		Content:     req.Content,
		Description: req.Description,
		IsSystem:    false,
	}
	if err := tmpl.Validate(); err != nil {
		return model.Template{}, badRequestError(err.Error())
	}
	if err := store.CreateTemplate(ctx, &tmpl); err != nil {
		logger.ErrorF(ctx, "[Template] Failed to create template %q: %v", req.Key, err)
		return model.Template{}, internalError(errTemplateCreateFailed)
	}
	return tmpl, nil
}

func listTemplates(ctx context.Context) ([]model.Template, error) {
	templates, err := store.ListTemplates(ctx)
	if err != nil {
		logger.ErrorF(ctx, "[Template] Failed to list templates: %v", err)
		return nil, internalError(errTemplateListFailed)
	}
	return templates, nil
}

func getTemplate(ctx context.Context, key string) (model.Template, error) {
	tmpl, err := store.GetTemplateByKey(ctx, key)
	if err != nil {
		return model.Template{}, mapTemplateRepoError(ctx, "get", err, errTemplateGetFailed)
	}
	return tmpl, nil
}

func updateTemplate(ctx context.Context, key string, req UpdateTemplateRequest) (model.Template, error) {
	tmpl, err := store.GetTemplateByKey(ctx, key)
	if err != nil {
		return model.Template{}, mapTemplateRepoError(ctx, "update lookup", err, errTemplateUpdateFailed)
	}

	tmpl.Name = req.Name
	tmpl.Type = req.Type
	tmpl.Subject = req.Subject
	tmpl.Content = req.Content
	tmpl.Description = req.Description
	if err := tmpl.Validate(); err != nil {
		return model.Template{}, badRequestError(err.Error())
	}
	if err := store.SaveTemplate(ctx, &tmpl); err != nil {
		logger.ErrorF(ctx, "[Template] Failed to save template %q: %v", key, err)
		return model.Template{}, internalError(errTemplateUpdateFailed)
	}
	return tmpl, nil
}

func deleteTemplate(ctx context.Context, key string) error {
	tmpl, err := store.GetTemplateByKey(ctx, key)
	if err != nil {
		return mapTemplateRepoError(ctx, "delete lookup", err, errTemplateDeleteFailed)
	}
	if tmpl.IsSystem {
		return badRequestError(SystemTemplateCannotDelete)
	}
	if err := store.DeleteTemplate(ctx, &tmpl); err != nil {
		logger.ErrorF(ctx, "[Template] Failed to delete template %q: %v", key, err)
		return internalError(errTemplateDeleteFailed)
	}
	return nil
}

// Lookup reads the template for an outbound message by key.
func Lookup(ctx context.Context, key string) (model.Template, error) {
	return store.GetTemplateByKey(ctx, key)
}
