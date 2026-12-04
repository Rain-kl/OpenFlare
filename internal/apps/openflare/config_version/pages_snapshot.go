// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package config_version

import (
	"context"
	"errors"
	"fmt"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
)

func buildPagesRouteSnapshot(
	ctx context.Context,
	route *model.ProxyRoute,
) (originURL string, upstreams []string, pagesProjectID *uint, deployment *edgeconfig.PagesDeployment, err error) {
	if route == nil {
		return "", nil, nil, nil, errors.New("invalid Pages route configuration")
	}
	projectID := uint(0)
	if route.PagesProjectID != nil {
		projectID = *route.PagesProjectID
	}
	deployment, err = pages.DescribeRouteDeployment(ctx, projectID)
	if err != nil {
		return "", nil, nil, nil, fmt.Errorf("invalid Pages configuration for route %s: %w", route.SiteName, err)
	}
	originURL = fmt.Sprintf("openflare-pages://project/%d", projectID)
	return originURL, []string{originURL}, route.PagesProjectID, deployment, nil
}
