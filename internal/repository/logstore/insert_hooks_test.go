// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/model"
)

func TestGormAccessRowProjection(t *testing.T) {
	ResetForTest()
	SetConfigReader(func(_ context.Context, key string) (string, error) {
		return "", nil
	})
	defer ResetForTest()

	s := newTestGormStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	records := []*model.OpenFlareAccessLog{
		{NodeID: "n1", LoggedAt: now, RemoteAddr: "1.1.1.1", StatusCode: 200, BytesSent: 100},
		{NodeID: "n1", LoggedAt: now, RemoteAddr: "2.2.2.2", StatusCode: 404},
	}
	projected := AccessRows(records)
	if len(projected) != 2 || projected[0].RemoteAddr != "1.1.1.1" || projected[0].BytesSent != 100 || projected[1].StatusCode != 404 {
		t.Fatalf("projection mismatch: %+v", projected)
	}
	// 投影不写库。
	rows, err := s.List(ctx, model.OpenFlareAccessLogQuery{NodeID: "n1"})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("projection must not write rows, got %d", len(rows))
	}
	// flush 后可见。
	if err := s.BatchInsertNodeAccessLogs(ctx, projected); err != nil {
		t.Fatalf("flush: %v", err)
	}
	rows, err = s.List(ctx, model.OpenFlareAccessLogQuery{NodeID: "n1"})
	if err != nil {
		t.Fatalf("list after flush: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("list after flush want 2, got %d", len(rows))
	}
}
