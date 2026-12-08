// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package objectstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
)

type localBackend struct {
	root string
}

func newLocalBackend(cfg LocalConfig) (*localBackend, error) {
	root := filepath.Clean(cfg.Root)
	if root == "" {
		return nil, errors.New("local root is required")
	}
	return &localBackend{root: root}, nil
}

func (b *localBackend) Put(ctx context.Context, key string, body io.Reader, size int64, _ string) (PutResult, error) {
	path, err := b.path(key)
	if err != nil {
		return PutResult{}, err
	}
	if size < 0 {
		return PutResult{}, errors.New("local object size must be non-negative")
	}
	if err := ctx.Err(); err != nil {
		return PutResult{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), storageDirPerm); err != nil {
		return PutResult{}, err
	}
	// Stage on the destination filesystem. A short write, failed reader or
	// ENOSPC must never truncate or unlink an already published object.
	file, err := os.CreateTemp(filepath.Dir(path), ".openflare-object-*")
	if err != nil {
		return PutResult{}, err
	}
	defer func() {
		_ = file.Close()
		_ = os.Remove(file.Name()) // only remove the staging file
	}()
	if err := writeLocalObject(ctx, file, body, size); err != nil {
		return PutResult{}, err
	}
	if err := file.Close(); err != nil {
		return PutResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return PutResult{}, err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return PutResult{}, err
	}
	// Persist the renamed directory entry as well as the object contents.
	// A successful file.Sync alone does not make the rename crash-durable.
	parent, err := os.Open(filepath.Dir(path)) //nolint:gosec // directory is inside the validated local root.
	if err != nil {
		return PutResult{}, err
	}
	if err := parent.Sync(); err != nil {
		_ = parent.Close()
		return PutResult{}, err
	}
	if err := parent.Close(); err != nil {
		return PutResult{}, err
	}
	return PutResult{Key: filepath.ToSlash(key)}, nil
}

func writeLocalObject(ctx context.Context, file *os.File, body io.Reader, size int64) error {
	written, err := io.Copy(file, io.LimitReader(body, size))
	if err != nil {
		return err
	}
	if written != size {
		return fmt.Errorf("local object size mismatch: got %d, want %d", written, size)
	}
	var extra [1]byte
	n, err := io.ReadFull(body, extra[:])
	if n != 0 {
		return errors.New("local object exceeds declared size")
	}
	if !errors.Is(err, io.EOF) {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := file.Chmod(storageFilePerm); err != nil {
		return err
	}
	return file.Sync()
}

func (b *localBackend) Get(_ context.Context, key string) (*Object, error) {
	path, err := b.path(key)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path) //nolint:gosec // path is constrained to the configured storage root.
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	contentType := mime.TypeByExtension(filepath.Ext(path))
	if contentType == "" {
		contentType = defaultContentType
	}
	return &Object{Body: file, ContentLength: info.Size(), ContentType: contentType}, nil
}

func (b *localBackend) getRange(ctx context.Context, key string, span ByteRange) (*Object, error) {
	obj, err := b.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	file, ok := obj.Body.(io.ReaderAt)
	if !ok || obj.ContentLength != span.Size {
		_ = obj.Body.Close()
		return nil, errors.New("stored object size does not match the requested version")
	}
	obj.Body = sectionBody{Reader: io.NewSectionReader(file, span.Offset, span.Length), Closer: obj.Body}
	obj.ContentLength = span.Length
	return obj, nil
}

func (b *localBackend) Delete(_ context.Context, key string) error {
	path, err := b.path(key)
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (b *localBackend) Test(_ context.Context) error {
	return os.MkdirAll(b.root, storageDirPerm)
}

func isWithinRoot(root, target string) bool {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	return err == nil && !strings.HasPrefix(rel, "..")
}

func (b *localBackend) path(key string) (string, error) {
	if filepath.IsAbs(key) {
		cleanPath := filepath.Clean(key)
		if isWithinRoot(b.root, cleanPath) {
			return cleanPath, nil
		}
	}
	cleanKey := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(key, "/")))
	if cleanKey == "." || cleanKey == "" || strings.HasPrefix(cleanKey, "..") {
		return "", fmt.Errorf("invalid local storage key %q", key)
	}
	path := filepath.Join(b.root, cleanKey)
	if !isWithinRoot(b.root, path) {
		return "", errors.New("storage key escapes local root")
	}
	return path, nil
}
