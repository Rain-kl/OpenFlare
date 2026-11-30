// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package pages

import (
	"context"
	"fmt"
	"strings"

	"github.com/Rain-kl/Wavelet/internal/model"
	"github.com/Rain-kl/Wavelet/internal/openflare/protocol"
	"github.com/Rain-kl/Wavelet/internal/repository"
	"github.com/Rain-kl/Wavelet/pkg/logger"

	"github.com/Rain-kl/Wavelet/internal/apps/upload"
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
func GetProjectLatestPackageMetadata(ctx context.Context, projectID uint) (*ProjectLatestPackageMetadata, error) {
	project, deployment, err := resolvePagesRelease(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if deployment.UploadID == 0 {
		if err := ensureDeploymentUploadRecord(ctx, deployment); err != nil {
			return nil, err
		}
		deployment, err = repository.GetPagesDeploymentByID(ctx, deployment.ID)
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

func getProjectOFPDRelease(ctx context.Context, project *model.PagesProject, active *model.PagesDeployment) (*protocol.PagesOFPDRelease, error) {
	if project.OFPDDeploymentID == nil {
		return nil, nil
	}
	delivery := active
	if active.ID != *project.OFPDDeploymentID {
		var err error
		delivery, err = repository.GetPagesDeploymentByID(ctx, *project.OFPDDeploymentID)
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

func pagesDeploymentModifiedUnix(deployment *model.PagesDeployment) int64 {
	if deployment.ActivatedAt != nil {
		return deployment.ActivatedAt.Unix()
	}
	return deployment.CreatedAt.Unix()
}
