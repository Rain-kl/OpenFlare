// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package repository

import (
	"context"
	"errors"

	"github.com/Rain-kl/OpenFlare/internal/model"
)

const sqliteDialect = "sqlite"

// ListPagesOrphanUploadCandidates returns at most 100 unreferenced, isolated
// Pages V2 upload records. Callers must still lock and recheck every condition
// before deleting a candidate.
func ListPagesOrphanUploadCandidates(
	ctx context.Context,
	input model.PagesOrphanUploadCandidateQuery,
) ([]model.Upload, error) {
	if input.SystemUserID == 0 || input.UploadType == "" || input.Marker == "" || input.CreatedBefore.IsZero() {
		return nil, errors.New("invalid pages orphan upload candidate query")
	}
	conn, err := pagesDB(ctx)
	if err != nil {
		return nil, err
	}
	markerPredicate, err := pagesOrphanMarkerPredicate(conn.Name())
	if err != nil {
		return nil, err
	}

	deploymentTable := (model.PagesDeployment{}).TableName()
	uploadTable := (model.Upload{}).TableName()
	var candidates []model.Upload
	err = conn.
		Model(&model.Upload{}).
		Where(uploadTable+".status = ?", model.UploadStatusUsed).
		Where(uploadTable+".user_id = ?", input.SystemUserID).
		Where(uploadTable+".type = ?", input.UploadType).
		Where(uploadTable+".created_at < ?", input.CreatedBefore).
		Where(markerPredicate, input.Marker).
		Where("NOT EXISTS (SELECT 1 FROM " + deploymentTable + " WHERE ofpd_upload_id = " + uploadTable + ".id OR upload_id = " + uploadTable + ".id)").
		Order(uploadTable + ".id ASC").
		Limit(model.PagesOrphanUploadCandidateLimit).
		Find(&candidates).Error
	if err != nil {
		return nil, err
	}
	return candidates, nil
}

func pagesOrphanMarkerPredicate(dialect string) (string, error) {
	switch dialect {
	case "postgres":
		return model.PagesOrphanMarkerPredicatePostgres, nil
	case sqliteDialect:
		return model.PagesOrphanMarkerPredicateSQLite, nil
	default:
		return "", errors.New("unsupported database dialect for Pages orphan cleanup")
	}
}
