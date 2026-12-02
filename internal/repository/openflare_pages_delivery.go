// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
)

func afterPagesDeadline(dialect string) string {
	// SQLite date columns can contain either an RFC3339 value or a timestamp
	// with a space separator. Compare normalized instants.
	if dialect == sqliteDialect {
		return "julianday(d.ofpd_retain_until) > julianday(?)"
	}
	return "d.ofpd_retain_until > ?"
}

// PagesDeliveryRow projects package metadata without opening either object.
type PagesDeliveryRow struct {
	ProjectID, DeploymentID, OFPDID                  uint
	Hash, Checksum, OFPDHash, OFPDType, OFPDMetadata string
	PackageSize, TotalSize, OFPDSize                 int64
	FileCount                                        int
	ReleaseSequence, OFPDSequence                    int64
	CreatedAt, OFPDCreatedAt                         time.Time
	ActivatedAt, OFPDActivatedAt                     *time.Time
}

// ListPagesDelivery reads the active ZIP and published OFPD from one database snapshot.
func ListPagesDelivery(ctx context.Context, ownerID uint64, projects []uint) ([]PagesDeliveryRow, error) {
	if ownerID == 0 || len(projects) == 0 {
		return nil, nil
	}
	conn, err := pagesDB(ctx)
	if err != nil {
		return nil, err
	}
	var rows []PagesDeliveryRow
	err = conn.Table("of_pages_projects AS p").Select(`p.id AS project_id, d.id AS deployment_id, d.checksum,
		d.file_count, d.total_size, d.created_at, d.activated_at, p.release_sequence,
		z.hash, z.file_size AS package_size, o.id AS ofpd_id, p.ofpd_release_sequence AS ofpd_sequence,
		o.created_at AS ofpd_created_at, o.activated_at AS ofpd_activated_at,
		u.hash AS ofpd_hash, u.type AS ofpd_type, u.file_size AS ofpd_size, u.metadata AS ofpd_metadata`).
		Joins("JOIN of_pages_deployments AS d ON d.id = p.active_deployment_id AND d.project_id = p.id").
		Joins("JOIN w_uploads AS z ON z.id = d.upload_id AND z.status IN ?", []model.UploadStatus{model.UploadStatusPending, model.UploadStatusUsed}).
		Joins("LEFT JOIN of_pages_deployments AS o ON o.id = p.ofpd_deployment_id AND o.project_id = p.id").
		Joins("LEFT JOIN w_uploads AS u ON u.id = o.ofpd_upload_id AND u.status IN ?", []model.UploadStatus{model.UploadStatusPending, model.UploadStatusUsed}).
		Where("p.enabled = ? AND p.owner_user_id = ? AND p.id IN ?", true, ownerID, projects).Order("p.id").Scan(&rows).Error
	return rows, err
}

// PagesReadWindow is the remaining authority to read a superseded artifact.
type PagesReadWindow struct {
	ProjectID, DeploymentID uint
	RetainUntil             time.Time
}

// ListPagesReadWindows returns the unexpired read windows of published projects.
func ListPagesReadWindows(ctx context.Context, ownerID uint64, projects []uint, now time.Time) ([]PagesReadWindow, error) {
	if ownerID == 0 || len(projects) == 0 {
		return nil, nil
	}
	conn, err := pagesDB(ctx)
	if err != nil {
		return nil, err
	}
	var rows []PagesReadWindow
	err = conn.Table("of_pages_deployments AS d").
		Select("d.project_id, d.id AS deployment_id, d.ofpd_retain_until AS retain_until").
		Joins("JOIN of_pages_projects AS p ON p.id = d.project_id AND p.enabled = ?", true).
		Where("p.owner_user_id = ? AND d.project_id IN ? AND d.ofpd_upload_id <> 0", ownerID, projects).
		Where(afterPagesDeadline(conn.Name()), now).
		Order("d.project_id, d.id").Scan(&rows).Error
	return rows, err
}

// PagesProjectOwnedBy is the lightweight owner check on the agent artifact path.
func PagesProjectOwnedBy(ctx context.Context, ownerID uint64, projectID uint) (bool, error) {
	if ownerID == 0 {
		return false, nil
	}
	conn, err := pagesDB(ctx)
	if err != nil {
		return false, err
	}
	var count int64
	err = conn.Model(&model.PagesProject{}).
		Where("id = ? AND owner_user_id = ? AND enabled = ?", projectID, ownerID, true).
		Count(&count).Error
	return count != 0, err
}

// PagesArtifactAccess binds a fixed artifact to its active or retiring state.
type PagesArtifactAccess struct {
	OFPDUploadID     uint64
	OFPDDeploymentID *uint
	OFPDRetainUntil  *time.Time
}

// GetReadablePagesArtifact selects the upload ID only while its version remains authorized.
func GetReadablePagesArtifact(ctx context.Context, projectID, deploymentID uint, now time.Time) (PagesArtifactAccess, error) {
	conn, err := pagesDB(ctx)
	if err != nil {
		return PagesArtifactAccess{}, err
	}
	var row PagesArtifactAccess
	err = conn.Table("of_pages_deployments AS d").Select("d.ofpd_upload_id, d.ofpd_retain_until, p.ofpd_deployment_id").
		Joins("JOIN of_pages_projects AS p ON p.id = d.project_id AND p.enabled = ?", true).
		Where("d.project_id = ? AND d.id = ? AND d.ofpd_upload_id <> 0", projectID, deploymentID).
		Where("(p.ofpd_deployment_id = d.id OR "+afterPagesDeadline(conn.Name())+")", now).Take(&row).Error
	return row, err
}
