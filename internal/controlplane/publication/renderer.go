// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package publication

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
)

// SupportFile is an immutable configuration asset.
type SupportFile = edgeconfig.SupportFile

type configBundle struct {
	SnapshotJSON     string
	SupportFilesJSON string
	Checksum         string
}

func renderSnapshotConfig(ctx context.Context, document snapshotDocument) (*configBundle, error) {
	snapshotJSON, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	files, err := buildCertificateSupportFiles(ctx, document.Routes)
	if err != nil {
		return nil, err
	}
	settings := document.EdgeSettings
	if settings.OriginErrorPageEnabled {
		files = append(files, SupportFile{
			Path:    edgeconfig.OriginErrorPageSupportPath,
			Content: edgeconfig.EffectiveOriginErrorPageHTML(settings),
		})
	}
	if settings.WAFBlockPageEnabled {
		files = append(files, SupportFile{
			Path:    edgeconfig.WAFBlockPageSupportPath,
			Content: edgeconfig.EffectiveWAFBlockPageHTML(settings),
		})
	}
	if settings.SWOfflineEnabled && len(settings.SWOfflineDomains) > 0 {
		files = append(files, edgeconfig.ServiceWorkerSupportFiles(settings)...)
	}
	encoded, err := json.Marshal(files)
	if err != nil {
		return nil, err
	}
	// Hash the exact persisted JSON through the same encoder used for node pulls.
	bundle := &configBundle{SnapshotJSON: string(snapshotJSON), SupportFilesJSON: string(encoded)}
	payload, err := edgeconfig.Encode(bundle.SnapshotJSON, bundle.SupportFilesJSON)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(payload))
	bundle.Checksum = hex.EncodeToString(digest[:])
	return bundle, nil
}
