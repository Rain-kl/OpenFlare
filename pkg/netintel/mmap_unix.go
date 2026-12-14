//go:build unix

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netintel

import (
	"fmt"
	"math"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func mmapReadOnlyFile(path string) ([]byte, func() error, error) {
	f, err := os.Open(path) //nolint:gosec // path is resolved inside configured netintel directory
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	size := info.Size()
	if size <= 0 {
		_ = f.Close()
		return nil, nil, fmt.Errorf("empty file for mmap: %s", path)
	}
	if size > int64(math.MaxInt) {
		_ = f.Close()
		return nil, nil, fmt.Errorf("file too large for mmap: %s", path)
	}
	rawFD := f.Fd()
	if rawFD > uintptr(math.MaxInt) {
		_ = f.Close()
		return nil, nil, fmt.Errorf("file descriptor out of range: %s", path)
	}
	data, mmapErr := unix.Mmap(int(rawFD), 0, int(size), unix.PROT_READ, unix.MAP_SHARED)
	if closeErr := f.Close(); closeErr != nil {
		if mmapErr == nil {
			_ = unix.Munmap(data)
			return nil, nil, closeErr
		}
		return nil, nil, mmapErr
	}
	if mmapErr != nil {
		return nil, nil, fmt.Errorf("mmap %s: %w", path, mmapErr)
	}
	return data, func() error {
		return unix.Munmap(data)
	}, nil
}

func fileIdentity(info os.FileInfo) uint64 {
	if info == nil {
		return 0
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0
	}
	return st.Ino
}
