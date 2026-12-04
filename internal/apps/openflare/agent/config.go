// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"

	"github.com/Rain-kl/OpenFlare/internal/repository"

	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"gorm.io/gorm"
)

func getActiveConfigMeta(ctx context.Context) (*protocol.ActiveConfigMeta, error) {
	version, err := repository.GetActivePingoraConfigMetadata(ctx)
	if err != nil {
		return nil, err
	}
	return &protocol.ActiveConfigMeta{
		Version:         version.Version,
		Checksum:        version.Checksum,
		Engine:          version.Engine,
		ReleaseSequence: version.ReleaseSequence,
		PayloadChecksum: version.PayloadChecksum,
	}, nil
}

// GetActivePingoraConfig returns the dedicated active Pingora configuration.
func GetActivePingoraConfig(ctx context.Context) (*PingoraConfigResponse, error) {
	ctx = db.WithPrimaryReads(ctx)
	version, err := repository.GetActivePingoraConfigVersion(ctx)
	if err != nil {
		return nil, err
	}
	if version.PayloadChecksum == "" {
		return nil, errors.New(errNoActiveConfig)
	}
	source, err := repository.GetConfigVersionSource(ctx, version)
	if err != nil {
		return nil, err
	}
	payload, err := edgeconfig.Encode(source.SnapshotJSON, source.SupportFilesJSON)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(payload))
	if hex.EncodeToString(digest[:]) != version.PayloadChecksum {
		return nil, errors.New(errInvalidEdgeSnapshotDigest)
	}
	return &PingoraConfigResponse{
		Version:         version.Version,
		Checksum:        version.Checksum,
		Engine:          version.Engine,
		ReleaseSequence: version.ReleaseSequence,
		PayloadJSON:     payload,
		PayloadChecksum: version.PayloadChecksum,
		CreatedAt:       version.CreatedAt,
	}, nil
}

var pagesScope struct {
	sync.Mutex
	version, checksum string
	projects          map[uint]struct{}
}

func activePagesScope(ctx context.Context, meta *protocol.ActiveConfigMeta) (map[uint]struct{}, error) {
	pagesScope.Lock()
	defer pagesScope.Unlock()
	if pagesScope.version == meta.Version && pagesScope.checksum == meta.PayloadChecksum && pagesScope.projects != nil {
		return pagesScope.projects, nil
	}
	release, err := repository.GetConfigVersionByVersion(ctx, meta.Version)
	if err != nil {
		return nil, err
	}
	source, err := repository.GetConfigVersionSource(ctx, release)
	if err != nil {
		return nil, err
	}
	projects, err := edgeconfig.PublishedPagesProjects(source.SnapshotJSON)
	if err != nil {
		return nil, err
	}
	pagesScope.version, pagesScope.checksum, pagesScope.projects = meta.Version, meta.PayloadChecksum, projects
	return projects, nil
}

func pingoraPagesProjectAllowed(ctx context.Context, ownerID uint64, projectID uint) (bool, error) {
	if ownerID == 0 {
		return false, nil
	}
	meta, err := getActiveConfigMeta(ctx)
	if isActiveConfigNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	projects, err := activePagesScope(ctx, meta)
	_, allowed := projects[projectID]
	if err != nil || !allowed {
		return false, err
	}
	return pages.ProjectOwnedBy(ctx, ownerID, projectID)
}

func isActiveConfigNotFound(err error) bool {
	return errors.Is(err, gorm.ErrRecordNotFound)
}

func loadActivePagesSnapshot(ctx context.Context) (string, error) {
	version, err := repository.GetActiveConfigVersion(ctx)
	if err != nil {
		return "", err
	}
	return version.SnapshotJSON, nil
}
