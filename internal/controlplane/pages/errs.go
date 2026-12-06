// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package pages provides logics and management for OpenFlare static page deployments.
package pages

import (
	"errors"
	"net/http"

	"gorm.io/gorm"
)

const (
	errPagesProjectNotFound           = "pages project was not found"
	errPagesSlugExists                = "pages project slug already exists"
	errPagesNameRequired              = "pages project name must not be empty"
	errPagesSlugInvalid               = "pages project slug may only contain lowercase letters, digits and hyphens"
	errPagesDeleteReferenced          = "pages project is referenced by rules and cannot be deleted"
	errPagesDeploymentNotFound        = "pages deployment was not found"
	errPagesDeploymentMismatch        = "pages deployment does not belong to this project"
	errPagesDeleteActiveDeploy        = "the active Pages deployment cannot be deleted"
	errPagesDeleteRetainedDeploy      = "the previous Pages deployment is still in its Edge read window"
	errPagesPackageMissing            = "missing Pages deployment archive"
	errPagesPackageURLRequired        = "enter the deployment archive download URL"
	errPagesPackageURLInvalid         = "invalid deployment archive URL; only HTTP and HTTPS are supported"
	errPagesPackageURLDownloadFailed  = "Failed to download deployment archive from URL"
	errPagesPackageURLTooLarge        = "Deployment archive at the URL exceeds the size limit"
	errPagesPackageNotZip             = "Pages deployment archive must be a .zip file" // legacy alias kept for tests
	errPagesPackageUnsupported        = "pages archives support zip, tar.gz, tar.xz, tar.bz2, tar and 7z formats only"
	errPagesPackageInvalidZip         = "Pages deployment archive is not a valid ZIP file" // legacy alias
	errPagesPackageInvalid            = "pages deployment archive is not a valid compressed archive"
	errPagesPackageEmpty              = "pages deployment archive must not be empty"
	errPagesPackageExtractedTooLarge  = "extracted Pages deployment exceeds the size limit"
	errPagesPackageFileTooLarge       = "a file in the Pages deployment archive exceeds the size limit"
	errPagesAPIProxyPathRequired      = "match path is required when the API reverse proxy is enabled"
	errPagesAPIProxyPathPrefix        = "API reverse proxy match path must start with '/'"
	errPagesAPIProxyPassRequired      = "backend URL is required when the API reverse proxy is enabled" //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errPagesAPIProxyPassInvalid       = "API reverse proxy backend must be a valid HTTP/HTTPS URL"      //nolint:gosec // false positive: this is an error message, not hardcoded credentials
	errPagesPackagePathEmpty          = "Pages deployment archive path is empty"
	errPagesPackageUploadMissing      = "pages deployment archive upload record was not found"
	errPagesPackageNotInActiveConfig  = "pages deployment is not included in the active configuration"
	errPagesDeploymentHashMissing     = "pages deployment archive hash is missing"
	errPagesInvalidSnapshotFormat     = "invalid configuration snapshot format"
	errPagesActorMissing              = "Unable to identify the current user"
	errPagesEntryFileMissing          = "The specified entry file does not exist in the active deployment"
	errPagesSourceNotFound            = "pages deployment source was not found"
	errPagesSourceTypeRequired        = "select a Pages deployment source type"
	errPagesSourceTypeUnsupported     = "unsupported Pages deployment source type"
	errPagesSourceRemoteFields        = "remote URL sources must not include GitHub or automatic update configuration"
	errPagesSourceRemoteURLRequired   = "provide the remote deployment archive URL"
	errPagesSourceRemoteURLInvalid    = "invalid remote archive URL; use HTTP/HTTPS without user information or fragments"
	errPagesSourceGitHubFields        = "GitHub Release sources must not include remote URL configuration"
	errPagesSourceRepositoryInvalid   = "invalid GitHub repository URL; use https://github.com/{owner}/{repo}"
	errPagesSourceSelectorInvalid     = "invalid GitHub Release selection mode"
	errPagesSourceAssetNameInvalid    = "GitHub Release asset name must be a safe filename"
	errPagesSourceCheckInterval       = "GitHub latest check interval must be between 5 and 1440 minutes"
	errPagesSourceAutoNotAvailable    = "Automatic updates will be available in a later stage and must remain disabled for now"
	errPagesSourceReleaseNotFound     = "no GitHub Release asset matches the configuration"
	errPagesSourceDigestInvalid       = "invalid GitHub Release asset digest format"
	errPagesSourceDigestMismatch      = "GitHub Release asset digest verification failed"
	errPagesSourceConfirmationNeeded  = "an asset in the same release was replaced; refresh and confirm the current version"
	errPagesSourceConfirmationStale   = "the confirmed version has changed; refresh and confirm again"
	errPagesSourceInitialCheckWarning = "Deployment source saved, but the initial check could not be enqueued; run a manual check later"
	errPagesSourceCheckUnsupported    = "remote URL sources do not support update checks; use Sync now"
	errPagesSourceActionBusy          = "a Pages deployment source task is already running"
	errPagesSourceActionInvalid       = "invalid Pages deployment source task parameters"
	errPagesSourceActionStale         = "Pages deployment source configuration changed; task skipped"
	errPagesSourceLeaseLost           = "pages deployment source task ownership is no longer valid"
	errPagesSourceLeaseExpired        = "Previous Pages deployment source task lease expired"
	errPagesSourceSyncFailed          = "pages deployment source synchronization failed"
	errPagesSourceTaskDispatchFailed  = "failed to enqueue Pages deployment source task"
	errPagesSourceInternal            = "Pages deployment source operation failed; please try again later"
	errPagesOperationFailed           = "pages operation failed"
)

// logicError carries an explicit HTTP status for handler mapping.
type logicError struct {
	status int
	msg    string
}

func (e *logicError) Error() string { return e.msg }

func newValidationError(msg string) error {
	return &logicError{status: http.StatusBadRequest, msg: msg}
}

func newNotFoundError(msg string) error {
	return &logicError{status: http.StatusNotFound, msg: msg}
}

func newConflictError(msg string) error {
	return &logicError{status: http.StatusConflict, msg: msg}
}

func newInternalError(msg string) error {
	return &logicError{status: http.StatusInternalServerError, msg: msg}
}

// Exported constants and error classifier for HTTP transport handlers in apps/openflare/pages.
const (
	ErrPagesProjectNotFound        = errPagesProjectNotFound
	ErrPagesNameRequired           = errPagesNameRequired
	ErrPagesPackageMissing         = errPagesPackageMissing
	ErrPagesPackageURLRequired     = errPagesPackageURLRequired
	ErrPagesActorMissing           = errPagesActorMissing
	ErrPagesSourceNotFound         = errPagesSourceNotFound
	ErrPagesSourceActionInvalid    = errPagesSourceActionInvalid
	ErrPagesSourceCheckUnsupported = errPagesSourceCheckUnsupported
	ErrPagesSourceActionBusy       = errPagesSourceActionBusy
	ErrPagesSourceInternal         = errPagesSourceInternal
	ErrPagesOperationFailed        = errPagesOperationFailed
)

// ClassifyError maps typed domain errors and record-not-found errors to HTTP statuses.
func ClassifyError(err error) (status int, msg string, matched bool) {
	if err == nil {
		return 0, "", false
	}
	var le *logicError
	if errors.As(err, &le) {
		return le.status, le.msg, true
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return http.StatusNotFound, "", true
	}
	return 0, "", false
}
