// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package netintel

import (
	"os"
	"runtime"
	"sync/atomic"
)

type datasetFileFingerprint struct {
	path      string
	sizeBytes int64
	modUnixNs int64
	inode     uint64
	sha256    string
	embedded  bool
}

func fingerprintFromStat(path string, info os.FileInfo, sha256Hex string) datasetFileFingerprint {
	if info == nil {
		return datasetFileFingerprint{path: path, sha256: sha256Hex}
	}
	return datasetFileFingerprint{
		path:      path,
		sizeBytes: info.Size(),
		modUnixNs: info.ModTime().UnixNano(),
		inode:     fileIdentity(info),
		sha256:    sha256Hex,
	}
}

type mmapCleanupState struct {
	unmap  func() error
	closed atomic.Bool
}

type mmapHandle struct {
	data  []byte
	state *mmapCleanupState
	refs  atomic.Int32
}

func newMmapHandle(data []byte, unmap func() error) *mmapHandle {
	state := &mmapCleanupState{unmap: unmap}
	h := &mmapHandle{
		data:  data,
		state: state,
	}
	h.refs.Store(1)
	if unmap != nil {
		runtime.AddCleanup(h, func(s *mmapCleanupState) {
			if s.closed.CompareAndSwap(false, true) && s.unmap != nil {
				_ = s.unmap()
			}
		}, state)
	}
	return h
}

func (h *mmapHandle) retain() *mmapHandle {
	if h == nil {
		return nil
	}
	h.refs.Add(1)
	return h
}

func (h *mmapHandle) release() {
	if h == nil {
		return
	}
	if h.refs.Add(-1) == 0 && h.state != nil {
		if h.state.closed.CompareAndSwap(false, true) && h.state.unmap != nil {
			_ = h.state.unmap()
		}
	}
}
