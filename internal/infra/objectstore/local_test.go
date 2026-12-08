// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package objectstore

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestLocalBackendRoundTrip(t *testing.T) {
	backend, err := newLocalBackend(LocalConfig{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("newLocalBackend() returned error: %v", err)
	}
	ctx := context.Background()
	const key = "uploads/2026/06/13/test.txt"
	const content = "wavelet storage"

	storedResult, err := backend.Put(ctx, key, bytes.NewBufferString(content), int64(len(content)), "text/plain")
	if err != nil {
		t.Fatalf("Put(%q) returned error: %v", key, err)
	}
	if storedResult.Key != key {
		t.Errorf("Put(%q) key = %q, want %q", key, storedResult.Key, key)
	}

	object, err := backend.Get(ctx, key)
	if err != nil {
		t.Fatalf("Get(%q) returned error: %v", key, err)
	}
	got, err := io.ReadAll(object.Body)
	if err != nil {
		t.Fatalf("ReadAll(Get(%q)) returned error: %v", key, err)
	}
	if err := object.Body.Close(); err != nil {
		t.Fatalf("Close(Get(%q)) returned error: %v", key, err)
	}
	if string(got) != content {
		t.Errorf("Get(%q) content = %q, want %q", key, got, content)
	}

	if err := backend.Delete(ctx, key); err != nil {
		t.Fatalf("Delete(%q) returned error: %v", key, err)
	}
	if _, err := backend.Get(ctx, key); err == nil {
		t.Errorf("Get(%q) after Delete() returned nil error", key)
	}

	// Test key with leading slash
	slashKey := "/uploads/2026/06/13/slash_test.txt"
	putSlashRes, err := backend.Put(ctx, slashKey, bytes.NewBufferString(content), int64(len(content)), "text/plain")
	if err != nil {
		t.Fatalf("Put(%q) returned error: %v", slashKey, err)
	}
	if putSlashRes.Key != slashKey {
		t.Errorf("Put(%q) key = %q, want %q", slashKey, putSlashRes.Key, slashKey)
	}
	objSlash, err := backend.Get(ctx, slashKey)
	if err != nil {
		t.Fatalf("Get(%q) returned error: %v", slashKey, err)
	}
	_ = objSlash.Body.Close()
}

type failingObjectReader struct{}

func (failingObjectReader) Read(p []byte) (int, error) {
	return copy(p, "partial"), syscall.ENOSPC
}

func TestLocalBackendFailedWritePreservesExistingObject(t *testing.T) {
	root := t.TempDir()
	backend, err := newLocalBackend(LocalConfig{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const key = "fixture.txt"
	const original = "original object"
	if _, err := backend.Put(ctx, key, strings.NewReader(original), int64(len(original)), "text/plain"); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		body io.Reader
		size int64
	}{
		{name: "short body", body: strings.NewReader("short"), size: 10},
		{name: "excess body", body: strings.NewReader("excess"), size: 3},
		{name: "read failure", body: failingObjectReader{}, size: 100},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := backend.Put(ctx, key, tt.body, tt.size, "text/plain"); err == nil {
				t.Errorf("Put(%s) succeeded; want failure", tt.name)
			}
			data, err := os.ReadFile(filepath.Join(root, key))
			if err != nil || string(data) != original {
				t.Errorf("stored bytes = %q, %v; want original object", data, err)
			}
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 1 {
				t.Errorf("storage directory = %v, %v; want only original object", entries, err)
			}
			// Reseed for the next independent failure case, including on the old implementation.
			if err := os.WriteFile(filepath.Join(root, key), []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
		})
	}
}
