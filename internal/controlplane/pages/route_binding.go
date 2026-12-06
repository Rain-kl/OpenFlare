// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package pages

import (
	"context"
	"errors"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages/internal/store"
)

var (
	// ErrRouteProjectDisabled indicates that the project is disabled.
	ErrRouteProjectDisabled = errors.New("pages project is disabled")
	// ErrRouteProjectNoDeployment indicates that the project has no active deployment.
	ErrRouteProjectNoDeployment = errors.New("pages project has no active deployment")
)

// ValidateRouteBinding reports whether the project can serve a Pages route.
func ValidateRouteBinding(ctx context.Context, projectID uint) error {
	project, err := store.GetPagesProjectByID(ctx, projectID)
	if err != nil {
		return err
	}
	return validateRouteProject(project)
}

// LockRouteBinding locks the previous or next project in the caller's transaction.
func LockRouteBinding(ctx context.Context, projectID uint, validate bool) error {
	project, err := store.LockPagesProjectByIDTx(ctx, projectID)
	if err != nil || !validate {
		return err
	}
	return validateRouteProject(project)
}

func validateRouteProject(project *store.PagesProject) error {
	if !project.Enabled {
		return ErrRouteProjectDisabled
	}
	if project.ActiveDeploymentID == nil || *project.ActiveDeploymentID == 0 {
		return ErrRouteProjectNoDeployment
	}
	return nil
}

// ProjectOwnedBy checks whether the enabled project belongs to the requesting node owner.
func ProjectOwnedBy(ctx context.Context, ownerID uint64, projectID uint) (bool, error) {
	return store.PagesProjectOwnedBy(ctx, ownerID, projectID)
}
