// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"fmt"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
)

func buildPagesRouteSnapshot(
	ctx context.Context,
	route site.SnapshotRoute,
) (originURL string, upstreams []string, pagesProjectID *uint, deployment *edgeconfig.PagesDeployment, err error) {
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
