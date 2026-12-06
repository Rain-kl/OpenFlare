// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"errors"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages"

	"gorm.io/gorm"
)

func pingoraPagesProjectAllowed(ctx context.Context, ownerID uint64, projectID uint) (bool, error) {
	if ownerID == 0 {
		return false, nil
	}
	meta, err := publication.ActiveSiteMetadata(ctx)
	if isActiveConfigNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	projects, err := publication.PublishedPagesProjects(ctx, meta)
	_, allowed := projects[projectID]
	if err != nil || !allowed {
		return false, err
	}
	return pages.ProjectOwnedBy(ctx, ownerID, projectID)
}

func isActiveConfigNotFound(err error) bool {
	return errors.Is(err, gorm.ErrRecordNotFound)
}
