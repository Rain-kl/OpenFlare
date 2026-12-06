// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/publication/internal/store"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
)

// SiteRelease is the immutable configuration release read by the Agent.
type SiteRelease struct {
	protocol.ActiveConfigMeta
	SourceVersion    string
	SnapshotJSON     string
	SupportFilesJSON string
	CreatedAt        time.Time
}

func siteRelease(row *store.ConfigVersionRow) *SiteRelease {
	return &SiteRelease{
		ActiveConfigMeta: protocol.ActiveConfigMeta{
			Version: row.Version, Checksum: row.Checksum, Engine: row.Engine,
			ReleaseSequence: row.ReleaseSequence, PayloadChecksum: row.PayloadChecksum,
		},
		SourceVersion: row.SourceVersion, SnapshotJSON: row.SnapshotJSON,
		SupportFilesJSON: row.SupportFilesJSON, CreatedAt: row.CreatedAt,
	}
}

// ActiveSiteRelease loads the active release for a runtime engine.
func ActiveSiteRelease(ctx context.Context, engine string) (*SiteRelease, error) {
	row, err := store.GetActiveConfigVersionByEngine(ctx, engine)
	if err != nil {
		return nil, err
	}
	return siteRelease(row), nil
}

// ActiveSiteMetadata reads the current Pingora release identity from the primary database.
func ActiveSiteMetadata(ctx context.Context) (*protocol.ActiveConfigMeta, error) {
	row, err := store.GetActivePingoraConfigMetadata(ctx)
	if err != nil {
		return nil, err
	}
	release := siteRelease(row)
	return &release.ActiveConfigMeta, nil
}

// SiteReleaseByVersion reads the immutable release identified by version.
func SiteReleaseByVersion(ctx context.Context, version string) (*SiteRelease, error) {
	row, err := store.GetConfigVersionByVersion(ctx, version)
	if err != nil {
		return nil, err
	}
	return siteRelease(row), nil
}

// SiteReleaseSource follows the shared source pointer used by older releases.
func SiteReleaseSource(ctx context.Context, release *SiteRelease) (*SiteRelease, error) {
	if release.SourceVersion == "" {
		return release, nil
	}
	return SiteReleaseByVersion(ctx, release.SourceVersion)
}

// ActiveSiteSnapshot loads the current source JSON for legacy Pages takeout.
func ActiveSiteSnapshot(ctx context.Context) (string, error) {
	release, err := ActiveSiteRelease(ctx, node.EnginePingora)
	if err != nil {
		return "", err
	}
	source, err := SiteReleaseSource(ctx, release)
	if err != nil {
		return "", err
	}
	return source.SnapshotJSON, nil
}

// SiteRevisions returns the committed and compiled source revisions.
func SiteRevisions(ctx context.Context) (source, compiled int64, err error) {
	state, err := store.GetEdgeSnapshotState(ctx)
	return state.SourceRevision, state.CompiledRevision, err
}

// CommitSiteSnapshot publishes a candidate only while its source revision is current.
func CommitSiteSnapshot(ctx context.Context, revision int64, snapshotJSON, supportFilesJSON, checksum string) (bool, error) {
	return store.CommitSnapshot(ctx, revision, &store.ConfigVersionRow{
		SnapshotJSON: snapshotJSON, SupportFilesJSON: supportFilesJSON, Checksum: checksum, PayloadChecksum: checksum,
	})
}

// ErrSiteReleaseChanged reports that another site release replaced the requested payload.
var ErrSiteReleaseChanged = errors.New("configuration resource changed")

// PullSitePayload returns the verified payload for the requested release sequence.
func PullSitePayload(ctx context.Context, sequence int64) (string, error) {
	ctx = db.WithPrimaryReads(ctx)
	release, err := ActiveSiteRelease(ctx, node.EnginePingora)
	if err != nil {
		return "", err
	}
	if release.PayloadChecksum == "" {
		return "", errors.New("no active configuration version")
	}
	source, err := SiteReleaseSource(ctx, release)
	if err != nil {
		return "", err
	}
	payload, err := edgeconfig.Encode(source.SnapshotJSON, source.SupportFilesJSON)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(payload))
	if hex.EncodeToString(digest[:]) != release.PayloadChecksum {
		return "", errors.New("published edge snapshot checksum does not match")
	}
	if release.ReleaseSequence != sequence {
		return "", ErrSiteReleaseChanged
	}
	return payload, nil
}

var pagesScope struct {
	sync.Mutex
	version, checksum string
	projects          map[uint]struct{}
}

// PublishedPagesProjects returns the Pages project IDs authorized by an immutable site release.
func PublishedPagesProjects(ctx context.Context, meta *protocol.ActiveConfigMeta) (map[uint]struct{}, error) {
	pagesScope.Lock()
	defer pagesScope.Unlock()
	if pagesScope.version == meta.Version && pagesScope.checksum == meta.PayloadChecksum && pagesScope.projects != nil {
		return pagesScope.projects, nil
	}
	release, err := SiteReleaseByVersion(ctx, meta.Version)
	if err != nil {
		return nil, err
	}
	source, err := SiteReleaseSource(ctx, release)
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
