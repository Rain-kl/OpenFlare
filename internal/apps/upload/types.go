// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package upload

import (
	"io"

	"github.com/Rain-kl/OpenFlare/internal/model"
)

// IngestPolicy controls how ingest handles hash collisions and record creation.
type IngestPolicy int

const (
	// PolicyCreate always stores a new object and creates a new upload record.
	PolicyCreate IngestPolicy = iota

	// PolicyDedupNewRecord reuses an existing object path on hash match but creates a new record and stats delta.
	PolicyDedupNewRecord

	// PolicyResolveExisting returns an existing upload on hash match without creating a record or stats delta.
	PolicyResolveExisting
)

// ObjectKeyFn builds the storage object key for a new upload.
type ObjectKeyFn func(id uint64, ext string) string

// IngestRequest describes a programmatic file ingest operation.
type IngestRequest struct {
	UserID uint64
	Type   string

	AccessMode *int
	Status     model.UploadStatus

	Reader    io.Reader
	Size      int64
	FileName  string
	MimeType  string
	Extension string
	Hash      string

	Metadata model.UploadMetadata
	Policy   IngestPolicy

	ObjectKeyFn ObjectKeyFn

	// SkipExtensionCheck bypasses the configured upload extension whitelist.
	SkipExtensionCheck bool
}

// IngestResult reports the outcome of an ingest operation.
type IngestResult struct {
	Upload   model.Upload
	Created  bool
	Stored   bool
	Resolved bool
}

// OpenedUploadObject is the upload-domain view of a stored object stream.
type OpenedUploadObject struct {
	Body          io.ReadCloser
	ContentType   string
	ContentLength int64
	Upload        model.Upload
}

// Close closes the object body when present.
func (o OpenedUploadObject) Close() error {
	if o.Body == nil {
		return nil
	}
	return o.Body.Close()
}
