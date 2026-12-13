// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package observability

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/gin-gonic/gin"
)

type intelligenceStatus struct {
	security.AnalysisProgress
	Enabled         bool     `json:"enabled"`
	Capture         bool     `json:"capture"`
	RetentionDays   int      `json:"retention_days"`
	DetectorRunning bool     `json:"detector_running"`
	ScorerRunning   bool     `json:"scorer_running"`
	Failed          bool     `json:"failed"`
	Rate            float64  `json:"rate"`
	ETASeconds      *int64   `json:"eta_seconds"`
	Database        string   `json:"database"`
	Tables          []string `json:"tables"`
}

func readIntelligence(ctx context.Context, runtime func() (bool, bool, bool, float64)) (intelligenceStatus, error) {
	var v intelligenceStatus
	values, err := settings.PrimaryValues(ctx, []string{model.ConfigKeyIntelligenceEngineEnabled, model.ConfigKeyRequestDetailCaptureEnabled, model.ConfigKeyRequestDetailRetentionDays})
	if err != nil {
		return v, err
	}
	const enabled = "true"
	v.Enabled = values[model.ConfigKeyIntelligenceEngineEnabled] == enabled
	v.Capture = values[model.ConfigKeyRequestDetailCaptureEnabled] == enabled
	v.RetentionDays = settings.RequestDetailDays(values[model.ConfigKeyRequestDetailRetentionDays])
	v.AnalysisProgress, err = security.ReadProgress(ctx)
	if err != nil {
		return v, err
	}
	v.DetectorRunning, v.ScorerRunning, v.Failed, v.Rate = runtime()
	v.Processing = v.Processing && v.Enabled && v.ScorerRunning && !v.Failed
	if v.Processing && v.Rate > 0 && v.Processed > 0 {
		seconds := int64(math.Ceil(float64(v.Total-v.Processed) / v.Rate))
		v.ETASeconds = &seconds
	} else {
		v.Rate = 0
	}
	st, err := logstore.Active(ctx)
	if err != nil {
		return v, err
	}
	v.Database, err = st.Status.ActiveDatabase(ctx)
	if err != nil {
		return v, err
	}
	v.Tables, err = st.AccessLogs.IntelligenceTables(ctx)
	return v, err
}

// IntelligenceHandler reports policy, live worker state and the durable replay checkpoint.
// @Summary 查询情报中心设置、检测进度及最近发现
// @Tags openflare-observability
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any{data=intelligenceStatus}
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 503 {object} response.Any
// @Router /api/v1/d/access-logs/intelligence [get]
func IntelligenceHandler(runtime func() (bool, bool, bool, float64)) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		if _, ok := requestAdmin(c); !ok {
			return
		}
		const timeout = 5 * time.Second
		ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
		defer cancel()
		v, err := readIntelligence(ctx, runtime)
		if err != nil {
			logger.ErrorF(ctx, "[Observability] intelligence status: %v", err)
			response.AbortWithError(c, http.StatusServiceUnavailable, errObservabilityOperation)
			return
		}
		c.JSON(http.StatusOK, response.OK(v))
	}
}

// ReplayIntelligenceHandler schedules an analysis of the retained request window.
// @Summary 重新分析近 30 天保留的请求
// @Tags openflare-observability
// @Produce json
// @Security SessionCookie
// @Success 200 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 409 {object} response.Any
// @Failure 503 {object} response.Any
// @Router /api/v1/d/access-logs/intelligence/replay [post]
func ReplayIntelligenceHandler(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if _, ok := requestAdmin(c); !ok {
		return
	}
	const timeout = 5 * time.Second
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	defer cancel()
	accepted, err := security.RequestReplay(ctx)
	if err != nil {
		logger.ErrorF(ctx, "[Observability] schedule intelligence replay: %v", err)
		response.AbortWithError(c, http.StatusServiceUnavailable, errObservabilityOperation)
		return
	}
	if !accepted {
		response.AbortConflict(c, errReplayUnavailable)
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}

// AssessmentTrendHandler reads retained scoring results, separately from the fast status poll.
// @Summary 按时段查询完成评分的不同来源 IP 数量
// @Tags openflare-observability
// @Produce json
// @Security SessionCookie
// @Param hours query int false "时间范围（小时）" Enums(1,6,24) default(1)
// @Success 200 {object} response.Any{data=[]security.AssessmentPoint}
// @Failure 400 {object} response.Any
// @Failure 403 {object} response.Any
// @Failure 404 {object} response.Any
// @Failure 503 {object} response.Any
// @Router /api/v1/d/access-logs/intelligence/trend [get]
func AssessmentTrendHandler(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if _, ok := requestAdmin(c); !ok {
		return
	}
	hours, err := strconv.Atoi(c.DefaultQuery("hours", "1"))
	if err != nil || (hours != 1 && hours != 6 && hours != 24) {
		response.AbortWithError(c, http.StatusBadRequest, "hours must be 1, 6 or 24")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	points, err := security.AssessmentTrend(ctx, hours, time.Now())
	if err != nil {
		logger.ErrorF(ctx, "[Observability] assessment trend: %v", err)
		response.AbortWithError(c, http.StatusServiceUnavailable, errObservabilityOperation)
		return
	}
	c.JSON(http.StatusOK, response.OK(points))
}
