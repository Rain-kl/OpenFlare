// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package ofpd builds randomly readable Pages deployment artifacts.
package ofpd

import (
	"crypto/sha256"
	"encoding/binary"
)

const (
	// Version identifies the on-disk format, independently of application versions.
	Version = 1
	// BlockSize is the length of a full decoded Pages block.
	BlockSize = 64 << 10
	// HeaderSize is the size of the fixed OFPD header.
	HeaderSize = 72
	// MaxRootSize bounds the authenticated directory advertised to readers.
	MaxRootSize = 1 << 20

	// MaxContentSize is the maximum total size of files inside an artifact.
	MaxContentSize = uint64(8) << 30

	pathPageSize     = 32 << 10
	blockPageEntries = 512
	blockRecordSize  = 56
	maxLogicalSize   = MaxContentSize + uint64(maxFiles)*(BlockSize-1)

	maxPathSize         = 2048
	maxPaths            = 8192
	pathRecord          = 52
	maxFiles            = 1000
	initialRootCapacity = 4 << 10
	codecRaw            = 0
	codecZstd           = 1
)

var littleEndian = binary.LittleEndian

// Descriptor locates the integrity root inside one immutable artifact.
type Descriptor struct {
	Size       int64
	RootOffset int64
	RootLength int
	RootDigest [sha256.Size]byte
}

type artifactSpan struct {
	offset uint64
	length uint32
	digest [sha256.Size]byte
}

func (span artifactSpan) appendTo(dst []byte) []byte {
	dst = littleEndian.AppendUint64(dst, span.offset)
	dst = littleEndian.AppendUint32(dst, span.length)
	return append(dst, span.digest[:]...)
}

type blockRecord struct {
	artifactSpan
	decoded uint32
	codec   byte
}

func (record blockRecord) appendTo(dst []byte) []byte {
	dst = record.artifactSpan.appendTo(dst)
	dst = littleEndian.AppendUint32(dst, record.decoded)
	return append(dst, record.codec, 0, 0, 0, 0, 0, 0, 0)
}

type pathRecordEntry struct {
	path      string
	size      uint64
	logical   uint64
	digest    [sha256.Size]byte
	directory bool
}

func (record pathRecordEntry) appendTo(dst []byte) []byte {
	dst = littleEndian.AppendUint16(dst, uint16(len(record.path))) //nolint:gosec // collected paths are bounded
	kind := byte(0)
	if record.directory {
		kind = 1
	}
	dst = append(dst, kind, 0)
	dst = littleEndian.AppendUint64(dst, record.logical)
	dst = littleEndian.AppendUint64(dst, record.size)
	dst = append(dst, record.digest[:]...)
	return append(dst, record.path...)
}

type pathPage struct {
	first string
	artifactSpan
}

func encodeRoot(logicalSize uint64, blockCount int, paths []pathPage, blocks []artifactSpan) []byte {
	root := make([]byte, 0, initialRootCapacity)
	root = littleEndian.AppendUint64(root, logicalSize)
	root = littleEndian.AppendUint32(root, uint32(blockCount))  //nolint:gosec // bounded by maxLogicalSize
	root = littleEndian.AppendUint32(root, uint32(len(paths)))  //nolint:gosec // bounded by maxPaths
	root = littleEndian.AppendUint32(root, uint32(len(blocks))) //nolint:gosec // bounded by maxLogicalSize
	for _, page := range paths {
		root = page.appendTo(root)
		root = littleEndian.AppendUint16(root, uint16(len(page.first))) //nolint:gosec // collected paths are bounded
		root = append(root, page.first...)
	}
	for _, page := range blocks {
		root = page.appendTo(root)
	}
	return root
}

func encodeHeader(descriptor Descriptor) [HeaderSize]byte {
	var header [HeaderSize]byte
	copy(header[:4], "OFPD")
	littleEndian.PutUint16(header[4:6], Version)
	littleEndian.PutUint16(header[6:8], HeaderSize)
	littleEndian.PutUint32(header[8:12], BlockSize)
	littleEndian.PutUint64(header[16:24], uint64(descriptor.Size))       //nolint:gosec // descriptor sizes come from write offsets
	littleEndian.PutUint64(header[24:32], uint64(descriptor.RootOffset)) //nolint:gosec // descriptor sizes come from write offsets
	littleEndian.PutUint32(header[32:36], uint32(descriptor.RootLength)) //nolint:gosec // bounded by MaxRootSize
	copy(header[40:72], descriptor.RootDigest[:])
	return header
}
