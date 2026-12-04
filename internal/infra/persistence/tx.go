// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package db

import (
	"context"
	"database/sql"

	"gorm.io/gorm"
)

type txContextKey struct{}

func withTx(ctx context.Context, tx *gorm.DB) context.Context {
	return context.WithValue(ctx, txContextKey{}, tx)
}

func txFromContext(ctx context.Context) *gorm.DB {
	if ctx == nil {
		return nil
	}
	tx, _ := ctx.Value(txContextKey{}).(*gorm.DB)
	return tx
}

// WithinTx executes fn inside a relational database transaction carried on ctx.
// Nested calls reuse the active transaction on ctx so cross-module operations share commit/rollback atomicity.
func WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	return withinTx(ctx, fn, false)
}

// WithinReadSnapshot executes related primary reads against one database snapshot.
// A transaction already carried on ctx keeps its original isolation level.
func WithinReadSnapshot(ctx context.Context, fn func(txCtx context.Context) error) error {
	return withinTx(ctx, fn, true)
}

func withinTx(ctx context.Context, fn func(context.Context) error, snapshot bool) error {
	if fn == nil {
		return nil
	}
	if txFromContext(ctx) != nil {
		return fn(ctx)
	}
	conn := DB(WithPrimaryReads(ctx))
	if conn == nil {
		return ErrDatabaseNotInitialized
	}
	run := func(tx *gorm.DB) error {
		return fn(withTx(ctx, tx))
	}
	if snapshot && conn.Name() == "postgres" {
		return conn.Transaction(run, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	}
	return conn.Transaction(run)
}

// WithoutTx clears any active transaction carried on ctx so detached post-tx or async cleanup
// does not inherit a finished transaction. Do not use it to start concurrent writes while the
// outer transaction is still open under single-connection SQLite.
func WithoutTx(ctx context.Context) context.Context {
	return context.WithValue(ctx, txContextKey{}, (*gorm.DB)(nil))
}

// InTx reports whether ctx currently carries an active transaction.
func InTx(ctx context.Context) bool {
	return txFromContext(ctx) != nil
}
