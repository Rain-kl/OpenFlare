// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upload

import (
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
)

const (
	maxUploadSize           = 32 * 1024 * 1024 // 32MB
	detectContentBytes      = 512              // http.DetectContentType 需要的最小字节数
	imageQualityLow         = "low"
	imageQualityMedium      = "medium"
	imageQualityHigh        = "high"
	imageQualityOrigin      = "origin"
	defaultPublicUploadType = "avatar"
	defaultUploadType       = "generic"
	fileStatsTrendDays      = 7
	accessCacheTTL          = 5 * time.Second
	defaultListPage         = 1
	defaultListPageSize     = 20
	maxListPageSize         = 100
	publicCacheMaxAgeHeader = "public, max-age=31536000"
	privateCacheNoCache     = "private, no-cache"

	// ReservedPagesDeploymentType is managed exclusively by the Pages domain.
	ReservedPagesDeploymentType = "openflare_pages_deployment"
	// ReservedComputeDeploymentType is managed by the compute deployment service.
	ReservedComputeDeploymentType = model.ComputeDeploymentUploadType
)

func isReservedUploadType(uploadType string) bool {
	return uploadType == ReservedPagesDeploymentType || uploadType == ReservedComputeDeploymentType
}
