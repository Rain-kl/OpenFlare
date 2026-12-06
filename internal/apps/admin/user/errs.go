// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package user 提供用户管理功能
package user

import (
	"errors"
	"net/http"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

const (
	userNotFound          = "user was not found"
	cannotDisable         = "administrator accounts cannot be disabled"
	cannotDelete          = "administrator accounts cannot be deleted"
	cannotDeleteSelf      = "the currently signed-in user cannot be deleted"
	listUsersFailed       = "Failed to get user list"
	updateUserFailed      = "Failed to update user status"
	deleteUserFailed      = "Failed to delete user"
	usernameExists        = "username already exists"
	usernameRequired      = "username must not be empty"
	passwordTooShort      = "password must contain at least 8 characters" //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	createUserFailed      = "Failed to create user"
	emailRequired         = "email address must not be empty"
	emailExists           = "email address is already registered"
	cannotRevokeSelfAdmin = "administrator privileges cannot be revoked from the currently signed-in user"
	updateUserInfoFailed  = "Failed to update user information"
	invalidUserParams     = "invalid request parameters"
	internalServerError   = "Internal server error"
)

type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string { return e.message }

func badRequestError(msg string) error {
	return &apiError{status: http.StatusBadRequest, message: msg}
}

func forbiddenError(msg string) error {
	return &apiError{status: http.StatusForbidden, message: msg}
}

func notFoundError(msg string) error {
	return &apiError{status: http.StatusNotFound, message: msg}
}

func internalError(msg string) error {
	return &apiError{status: http.StatusInternalServerError, message: msg}
}

func abortAdminUserError(c *gin.Context, err error) {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		response.AbortWithError(c, apiErr.status, apiErr.message)
		return
	}
	response.AbortInternal(c, internalServerError)
}
