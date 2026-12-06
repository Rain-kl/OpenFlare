// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package db

import (
	"context"
)

// ExportSQLiteSnapshot 生成包含 WAL 中已提交数据的一致性快照，目标文件须不存在或为空。
func ExportSQLiteSnapshot(ctx context.Context, path string) error {
	database := DB(ctx)
	if database == nil {
		return ErrDatabaseNotInitialized
	}
	return database.Exec("VACUUM INTO ?", path).Error
}
