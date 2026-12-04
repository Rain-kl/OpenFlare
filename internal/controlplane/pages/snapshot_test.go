// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package pages

import (
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages/internal/store"

	"github.com/stretchr/testify/require"
)

func TestBuildSnapshotPagesDeploymentRejectsUnsafeStoredPaths(t *testing.T) {
	deployment := &store.PagesDeployment{ID: 1, ProjectID: 1, Checksum: "checksum"}
	for _, project := range []*store.PagesProject{
		{ID: 1, RootDir: "../escape", EntryFile: "index.html"},
		{ID: 1, RootDir: "public", EntryFile: "/index.html"},
	} {
		_, err := buildSnapshotPagesDeployment(project, deployment)
		require.Error(t, err)
	}
}
