// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package performance

import (
	"errors"
	"net/http"

	cpperf "github.com/Rain-kl/OpenFlare/internal/controlplane/performance"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ListHandler lists OpenFlare Edge policies, parameter defaults, and eligible nodes.
// @Summary List OpenFlare Edge performance policies
// @Description The default policy is inherited by nodes without an explicit assignment.
// @Tags Performance Policies
// @Success 200 {object} response.Any{data=PolicyList}
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/performance-policies [get]
func ListHandler(c *gin.Context) {
	result, err := ListPolicies(c.Request.Context())
	if err != nil {
		abortPolicyError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(result))
}

// CreateHandler creates a named performance policy.
// @Summary Create an OpenFlare Edge performance policy
// @Tags Performance Policies
// @Param request body policyRequest true "Policy name and parameters"
// @Success 200 {object} response.Any{data=PolicyView}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/performance-policies [post]
func CreateHandler(c *gin.Context) {
	savePolicyHandler(c, 0)
}

// UpdateHandler updates the performance policy used by assigned nodes.
// @Summary Update an OpenFlare Edge performance policy
// @Tags Performance Policies
// @Param id path int true "Policy ID"
// @Param request body policyRequest true "Policy name and parameters"
// @Success 200 {object} response.Any{data=PolicyView}
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 500 {object} response.Any
// @Router /api/v1/d/performance-policies/{id}/update [post]
func UpdateHandler(c *gin.Context) {
	if id, ok := httpx.IDParam(c); ok {
		savePolicyHandler(c, id)
	}
}

// AssignHandler replaces the nodes that use the selected policy.
// @Summary Assign an OpenFlare Edge performance policy to a set of nodes
// @Tags Performance Policies
// @Param id path int true "Policy ID"
// @Param request body assignmentRequest true "Selected OpenFlare Edge node IDs"
// @Success 200 {object} response.Any
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any "The default performance policy is inherited automatically"
// @Failure 500 {object} response.Any
// @Router /api/v1/d/performance-policies/{id}/assign [post]
func AssignHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var request assignmentRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.AbortBadRequest(c, errInvalidParams)
		return
	}
	if err := assignPolicy(c.Request.Context(), id, request.NodeIDs); err != nil {
		abortPolicyError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// DeleteHandler deletes a policy and clears its assignments.
// @Summary Delete an OpenFlare Edge performance policy
// @Tags Performance Policies
// @Param id path int true "Policy ID"
// @Success 200 {object} response.Any
// @Failure 400 {object} response.Any
// @Failure 401 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any "The default performance policy is inherited automatically"
// @Failure 500 {object} response.Any
// @Router /api/v1/d/performance-policies/{id}/delete [post]
func DeleteHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	if err := deletePolicy(c.Request.Context(), id); err != nil {
		abortPolicyError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

func savePolicyHandler(c *gin.Context, id uint) {
	var request policyRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		response.AbortBadRequest(c, errInvalidParams)
		return
	}
	result, err := savePolicy(c.Request.Context(), id, request)
	if err != nil {
		abortPolicyError(c, err)
		return
	}
	c.JSON(http.StatusOK, response.OK(result))
}

func abortPolicyError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, errInvalidPolicy):
		response.AbortBadRequest(c, err.Error())
	case errors.Is(err, cpperf.ErrInvalidPerformancePolicyNodes):
		response.AbortBadRequest(c, errInvalidNodes)
	case errors.Is(err, cpperf.ErrInheritedPerformancePolicy):
		response.AbortConflict(c, errDefaultPolicy)
	case errors.Is(err, gorm.ErrRecordNotFound):
		response.AbortNotFound(c, errPolicyNotFound)
	default:
		logger.ErrorF(c.Request.Context(), "performance policy operation failed: %v", err)
		response.AbortInternal(c, errPolicyOperation)
	}
}
