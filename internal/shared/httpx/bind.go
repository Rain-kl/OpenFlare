// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package httpx provides shared Gin binding, route, and error helpers.
package httpx

import (
	"strconv"

	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/gin-gonic/gin"
)

const errInvalidParams = "invalid parameters"
const errInvalidID = "Invalid ID"

// BindJSON binds JSON body; returns false after aborting with 400.
func BindJSON(c *gin.Context, dst any) bool {
	if err := c.ShouldBindJSON(dst); err != nil {
		response.AbortBadRequest(c, errInvalidParams)
		return false
	}
	return true
}

// IDParam parses :id from the URL path.
func IDParam(c *gin.Context) (uint, bool) {
	return NamedIDParam(c, "id")
}

// NamedIDParam parses a named path parameter as a positive uint ID.
func NamedIDParam(c *gin.Context, name string) (uint, bool) {
	return positiveParam[uint](c, name, strconv.IntSize, errInvalidID)
}
