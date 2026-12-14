// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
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
		SnapshotJSON: row.SnapshotJSON, SupportFilesJSON: row.SupportFilesJSON, CreatedAt: row.CreatedAt,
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

// ActiveSiteSnapshot loads the current source JSON for Pages takeout.
func ActiveSiteSnapshot(ctx context.Context) (string, error) {
	release, err := ActiveSiteRelease(ctx, node.EnginePingora)
	if err != nil {
		return "", err
	}
	return release.SnapshotJSON, nil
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
	payload, err := verifiedSitePayload(release)
	if err != nil {
		return "", err
	}
	if release.ReleaseSequence != sequence {
		return "", ErrSiteReleaseChanged
	}
	return payload, nil
}

func verifiedSitePayload(release *SiteRelease) (string, error) {
	if release.PayloadChecksum == "" {
		return "", errors.New("no active configuration version")
	}
	payload, err := edgeconfig.Encode(release.SnapshotJSON, release.SupportFilesJSON)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(payload))
	if hex.EncodeToString(digest[:]) != release.PayloadChecksum {
		return "", errors.New("published edge snapshot checksum does not match")
	}
	return payload, nil
}

// SiteScope is an immutable site lookup for one publication. A confirmed route
// is a property of the request and does not confer any tenant permissions.
type SiteScope struct {
	meta            protocol.ActiveConfigMeta
	index           *edgeconfig.SiteIndex
	verificationErr error
}

var publishedSites struct {
	sync.Mutex
	current *SiteScope
}

// Confirms reports whether the claimed route was the enabled match in this
// exact release. Never relabel history by applying today's routes to old logs.
func (s *SiteScope) Confirms(host string, match *protocol.SiteMatch) bool {
	return s != nil && match != nil && match.RouteID > 0 && match.RouteID <= math.MaxInt64 &&
		match.ReleaseSequence > 0 && match.ReleaseSequence == s.meta.ReleaseSequence &&
		len(match.PayloadChecksum) == sha256.Size*2 && match.PayloadChecksum == s.meta.PayloadChecksum &&
		s.index.RouteID(host) == match.RouteID
}

// ActiveSiteScope takes the release identity from the primary, never from the agent.
func ActiveSiteScope(ctx context.Context) (*SiteScope, error) {
	meta, err := ActiveSiteMetadata(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := publishedSiteScope(ctx, meta)
	if err != nil {
		return nil, err
	}
	if scope.verificationErr != nil {
		return nil, scope.verificationErr
	}
	return scope, nil
}

// ActiveWAFIPGroupIDs resolves references against the current primary release.
func ActiveWAFIPGroupIDs(ctx context.Context) ([]uint, error) {
	meta, err := ActiveSiteMetadata(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := publishedSiteScope(ctx, meta)
	if err != nil {
		return nil, err
	}
	return scope.index.WAFIPGroupIDs()
}

// PublishedPagesProjects returns the Pages project IDs authorized by an immutable site release.
func PublishedPagesProjects(ctx context.Context, meta *protocol.ActiveConfigMeta) (map[uint]struct{}, error) {
	scope, err := publishedSiteScope(ctx, meta)
	if err != nil {
		return nil, err
	}
	return scope.index.PagesProjects, nil
}

func publishedSiteScope(ctx context.Context, meta *protocol.ActiveConfigMeta) (*SiteScope, error) {
	publishedSites.Lock()
	defer publishedSites.Unlock()
	if current := publishedSites.current; current != nil && current.meta == *meta {
		return current, nil
	}
	release, err := SiteReleaseByVersion(db.WithPrimaryReads(ctx), meta.Version)
	if err != nil {
		return nil, err
	}
	if release.ActiveConfigMeta != *meta {
		return nil, ErrSiteReleaseChanged
	}
	index, err := edgeconfig.IndexPublishedSites(release.SnapshotJSON)
	if err != nil {
		return nil, err
	}
	_, verificationErr := verifiedSitePayload(release)
	publishedSites.current = &SiteScope{meta: *meta, index: index, verificationErr: verificationErr}
	return publishedSites.current, nil
}
