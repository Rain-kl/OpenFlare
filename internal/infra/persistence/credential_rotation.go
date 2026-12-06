// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package db

import (
	"context"
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

// CredentialRotationCount reports the number of sealed values per field.
type CredentialRotationCount struct {
	Field      string
	Rotated    int
	AlreadyNew int
}

type sealedCredentialField struct {
	table  string
	column string
}

type sealedCredentialUpdate struct {
	field       sealedCredentialField
	id          uint
	oldValue    string
	replacement string
}

// CredentialRotation holds prepared updates for one column owned by a business module.
type CredentialRotation struct {
	Count   CredentialRotationCount
	updates []sealedCredentialUpdate
}

// PrepareCredentialRotation validates replacements for a column in the current transaction.
func PrepareCredentialRotation(ctx context.Context, table, column, prefix string, rewrap func(string) (string, error)) (CredentialRotation, error) {
	var rotation CredentialRotation
	var err error
	conn := DB(ctx).Session(&gorm.Session{Logger: gormlogger.Discard})
	rotation.Count, err = collectCredentialUpdates(conn, sealedCredentialField{table: table, column: column}, prefix, rewrap, &rotation.updates)
	return rotation, err
}

// Apply writes prepared replacements in the current transaction.
func (r CredentialRotation) Apply(ctx context.Context) error {
	conn := DB(ctx).Session(&gorm.Session{Logger: gormlogger.Discard})
	return writeCredentialUpdates(conn, r.updates)
}

func collectCredentialUpdates(tx *gorm.DB, field sealedCredentialField, prefix string, rewrap func(string) (string, error), updates *[]sealedCredentialUpdate) (CredentialRotationCount, error) {
	count := CredentialRotationCount{Field: field.table + "." + field.column}
	var rows []struct {
		ID    uint
		Value string
	}
	err := tx.Table(field.table).
		Clauses(clause.Select{Columns: []clause.Column{{Name: "id"}, {Name: field.column, Alias: "value"}}}).
		Where("SUBSTR(TRIM(?), 1, ?) = ?", clause.Column{Name: field.column}, len(prefix), prefix).
		Order("id").Scan(&rows).Error
	if err != nil {
		return count, fmt.Errorf("read %s: %w", count.Field, err)
	}
	for _, row := range rows {
		replacement, err := rewrap(row.Value)
		if err != nil {
			return count, fmt.Errorf("%s record %d: %w", count.Field, row.ID, err)
		}
		if replacement == row.Value {
			count.AlreadyNew++
			continue
		}
		count.Rotated++
		*updates = append(*updates, sealedCredentialUpdate{
			field: field, id: row.ID, oldValue: row.Value, replacement: replacement,
		})
	}
	return count, nil
}

func writeCredentialUpdates(tx *gorm.DB, updates []sealedCredentialUpdate) error {
	for _, update := range updates {
		column := clause.Column{Name: update.field.column}
		result := tx.Table(update.field.table).
			Where("id = ? AND ? = ?", update.id, column, update.oldValue).
			UpdateColumn(update.field.column, update.replacement)
		if result.Error != nil {
			// Driver errors can contain field values. Keep only the record location.
			return fmt.Errorf("could not write %s.%s record %d", update.field.table, update.field.column, update.id)
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("%s.%s record %d changed during rotation; stop all writers before retrying", update.field.table, update.field.column, update.id)
		}
	}
	return nil
}
