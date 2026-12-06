// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package pages

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/pages/internal/store"

	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/internal/openflare/protocol"
	"github.com/Rain-kl/OpenFlare/pkg/logger"

	"github.com/Rain-kl/OpenFlare/internal/apps/upload"
)

// ProjectLatestPackageMetadata describes the active package limits published to Agents.
type ProjectLatestPackageMetadata struct {
	DeploymentID    uint
	Hash            string
	PackageSize     int64
	FileCount       int
	TotalSize       int64
	ReleaseSequence int64
	ModifiedUnix    int64
	OFPD            *protocol.PagesOFPDDescriptor
	OFPDRelease     *protocol.PagesOFPDRelease
}

// GetProjectLatestPackageMetadata returns one coherent metadata snapshot for a
// project's currently active deployment.
func GetProjectLatestPackageMetadata(ctx context.Context, readSnapshot ActiveSnapshotReader, projectID uint) (*ProjectLatestPackageMetadata, error) {
	project, deployment, err := resolvePagesRelease(ctx, readSnapshot, projectID)
	if err != nil {
		return nil, err
	}
	if deployment.UploadID == 0 {
		if err := ensureDeploymentUploadRecord(ctx, deployment); err != nil {
			return nil, err
		}
		deployment, err = store.GetPagesDeploymentByID(ctx, deployment.ID)
		if err != nil {
			return nil, err
		}
	}
	if deployment.UploadID == 0 {
		return nil, newNotFoundError(errPagesDeploymentNotFound)
	}

	uploadRecord, err := upload.GetActiveUpload(ctx, deployment.UploadID)
	if err != nil {
		return nil, fmt.Errorf("pages deployment archive was not found: %w", err)
	}
	hash := strings.TrimSpace(uploadRecord.Hash)
	if hash == "" {
		hash = strings.TrimSpace(deployment.Checksum)
	}
	if hash == "" {
		return nil, newValidationError(errPagesDeploymentHashMissing)
	}
	metadata := &ProjectLatestPackageMetadata{
		DeploymentID:    deployment.ID,
		Hash:            hash,
		PackageSize:     uploadRecord.FileSize,
		FileCount:       deployment.FileCount,
		TotalSize:       deployment.TotalSize,
		ReleaseSequence: project.ReleaseSequence,
		ModifiedUnix:    pagesDeploymentModifiedUnix(deployment),
	}
	delivery, err := getProjectOFPDRelease(ctx, project, deployment)
	if err != nil {
		logger.WarnF(ctx, "[Pages] load OFPD release: project_id=%d error=%v", project.ID, err)
		return metadata, nil
	}
	metadata.OFPDRelease = delivery
	if delivery != nil && delivery.DeploymentID == deployment.ID {
		metadata.OFPD = &delivery.Descriptor
	}
	return metadata, nil
}

// DescribePagesDelivery projects all modern packages for the published sites in one read.
func DescribePagesDelivery(ctx context.Context, ownerID uint64, revision string, projects []uint) (protocol.PagesDelivery, error) {
	result := protocol.PagesDelivery{SiteRevision: revision, Projects: []protocol.PagesProjectLatestHashResponse{}, Retiring: []protocol.PagesRetiringRelease{}}
	rows, err := store.ListPagesDelivery(ctx, ownerID, projects)
	if err != nil {
		return result, err
	}
	retiring, err := store.ListPagesReadWindows(ctx, ownerID, projects, time.Now().UTC())
	if err != nil {
		return result, err
	}
	for _, entry := range retiring {
		result.Retiring = append(result.Retiring, protocol.PagesRetiringRelease{ProjectID: entry.ProjectID,
			DeploymentID: entry.DeploymentID, ReadUntil: entry.RetainUntil.Unix()})
	}
	for _, row := range rows {
		hash := strings.TrimSpace(row.Hash)
		if hash == "" {
			hash = strings.TrimSpace(row.Checksum)
		}
		entry := protocol.PagesProjectLatestHashResponse{ProjectID: row.ProjectID, DeploymentID: row.DeploymentID,
			Hash: hash, PackageSize: row.PackageSize, FileCount: row.FileCount, TotalSize: row.TotalSize,
			ReleaseSequence: row.ReleaseSequence, ModifiedUnix: pagesDeploymentModifiedUnix(&store.PagesDeployment{CreatedAt: row.CreatedAt, ActivatedAt: row.ActivatedAt})}
		if row.OFPDID != 0 {
			var metadata model.UploadMetadata
			if err := json.Unmarshal([]byte(row.OFPDMetadata), &metadata); err != nil {
				logger.WarnF(ctx, "[Pages] invalid OFPD delivery metadata: project_id=%d error=%v", row.ProjectID, err)
				continue
			}
			descriptor, err := decodeOFPDDescriptor(model.Upload{Type: row.OFPDType, Hash: row.OFPDHash, FileSize: row.OFPDSize, Metadata: metadata})
			if err != nil {
				logger.WarnF(ctx, "[Pages] invalid OFPD delivery descriptor: project_id=%d error=%v", row.ProjectID, err)
				continue
			}
			entry.OFPDRelease = &protocol.PagesOFPDRelease{ProjectID: row.ProjectID, DeploymentID: row.OFPDID,
				ReleaseSequence: row.OFPDSequence, Descriptor: *descriptor,
				ModifiedUnix: pagesDeploymentModifiedUnix(&store.PagesDeployment{CreatedAt: row.OFPDCreatedAt, ActivatedAt: row.OFPDActivatedAt})}
		}
		result.Projects = append(result.Projects, entry)
	}
	return result, nil
}

func getProjectOFPDRelease(ctx context.Context, project *store.PagesProject, active *store.PagesDeployment) (*protocol.PagesOFPDRelease, error) {
	if project.OFPDDeploymentID == nil {
		return nil, nil
	}
	delivery := active
	if active.ID != *project.OFPDDeploymentID {
		var err error
		delivery, err = store.GetPagesDeploymentByID(ctx, *project.OFPDDeploymentID)
		if err != nil {
			return nil, err
		}
	}
	if delivery.ProjectID != project.ID || delivery.OFPDUploadID == 0 {
		return nil, ErrOFPDUnavailable
	}
	_, descriptor, err := openOFPDMetadata(ctx, delivery.OFPDUploadID)
	if err != nil {
		return nil, err
	}
	return &protocol.PagesOFPDRelease{
		ProjectID:       project.ID,
		DeploymentID:    delivery.ID,
		ReleaseSequence: project.OFPDReleaseSequence,
		ModifiedUnix:    pagesDeploymentModifiedUnix(delivery),
		Descriptor:      *descriptor,
	}, nil
}

func pagesDeploymentModifiedUnix(deployment *store.PagesDeployment) int64 {
	if deployment.ActivatedAt != nil {
		return deployment.ActivatedAt.Unix()
	}
	return deployment.CreatedAt.Unix()
}
