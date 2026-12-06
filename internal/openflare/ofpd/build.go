// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package ofpd

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/openflare/pagesarchive"
	"github.com/klauspost/compress/zstd"
)

// Build writes one artifact to an empty seekable destination. The source is a
// private staging directory produced by the Pages archive validator.
func Build(ctx context.Context, destination io.WriteSeeker, source fs.FS) (Descriptor, error) {
	entries, err := collectPaths(ctx, source)
	if err != nil {
		return Descriptor{}, err
	}
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(BlockSize), zstd.WithEncoderCRC(false))
	if err != nil {
		return Descriptor{}, err
	}
	defer func() { _ = encoder.Close() }()
	out := &packWriter{destination: destination, encoder: encoder, pending: make([]byte, 0, BlockSize)}
	if _, err := out.write(make([]byte, HeaderSize)); err != nil {
		return Descriptor{}, err
	}
	for i := range entries {
		entry := &entries[i]
		if entry.directory {
			continue
		}
		if err := out.addFile(ctx, source, entry); err != nil {
			return Descriptor{}, fmt.Errorf("write OFPD member %q: %w", entry.path, err)
		}
	}
	return out.finish(entries)
}

func collectPaths(ctx context.Context, source fs.FS) ([]pathRecordEntry, error) {
	var entries []pathRecordEntry
	var files int
	var contentSize uint64
	err := fs.WalkDir(source, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		clean, err := pagesarchive.NormalizeLogicalPath(name, false)
		if err != nil || clean != name || len(name) > maxPathSize || len(entries) == maxPaths {
			return errors.New("invalid or oversized OFPD path index")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		record := pathRecordEntry{path: name, directory: info.IsDir()}
		if !record.directory {
			if !info.Mode().IsRegular() || info.Size() < 0 || files == maxFiles {
				return errors.New("invalid or oversized OFPD source member")
			}
			record.size = uint64(info.Size()) //nolint:gosec // checked above
			if record.size > MaxContentSize-contentSize {
				return errors.New("OFPD content size exceeds its limit")
			}
			contentSize += record.size
			files++
		}
		entries = append(entries, record)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if files == 0 {
		return nil, errors.New("empty OFPD package")
	}
	slices.SortFunc(entries, func(a, b pathRecordEntry) int { return strings.Compare(a.path, b.path) })
	return entries, nil
}

type packWriter struct {
	destination io.WriteSeeker
	offset      uint64
	logical     uint64
	pending     []byte
	compressed  []byte
	encoder     *zstd.Encoder
	blocks      []blockRecord
}

func (out *packWriter) write(data []byte) (artifactSpan, error) {
	span := artifactSpan{offset: out.offset, length: uint32(len(data))} //nolint:gosec // individual writes are bounded by the format
	n, err := out.destination.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return artifactSpan{}, err
	}
	out.offset += uint64(len(data))
	return span, nil
}

func (out *packWriter) writeIndex(data []byte) (artifactSpan, error) {
	span, err := out.write(data)
	if err == nil {
		span.digest = sha256.Sum256(data)
	}
	return span, err
}

func (out *packWriter) addFile(ctx context.Context, source fs.FS, entry *pathRecordEntry) (err error) {
	if len(out.pending) > 0 && entry.size > uint64(BlockSize-len(out.pending)) { //nolint:gosec // pending never exceeds BlockSize
		padding := BlockSize - len(out.pending)
		out.pending = out.pending[:BlockSize]
		clear(out.pending[BlockSize-padding:])
		out.logical += uint64(padding) //nolint:gosec // pending never exceeds BlockSize
		if err := out.flushBlock(); err != nil {
			return err
		}
	}
	if out.logical > maxLogicalSize || entry.size > maxLogicalSize-out.logical {
		return errors.New("OFPD logical space limit exceeded")
	}
	entry.logical = out.logical
	file, err := source.Open(entry.path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	digest := sha256.New()
	for remaining := entry.size; remaining > 0; {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := int(min(remaining, uint64(BlockSize-len(out.pending)))) //nolint:gosec // bounded by BlockSize
		start := len(out.pending)
		out.pending = out.pending[:start+n]
		data := out.pending[start:]
		if _, err := io.ReadFull(file, data); err != nil {
			return err
		}
		_, _ = digest.Write(data)
		remaining -= uint64(n)
		out.logical += uint64(n)
		if len(out.pending) == BlockSize {
			if err := out.flushBlock(); err != nil {
				return err
			}
		}
	}
	var extra [1]byte
	if n, err := io.ReadFull(file, extra[:]); n != 0 || !errors.Is(err, io.EOF) {
		return errors.New("OFPD source file changed while reading")
	}
	copy(entry.digest[:], digest.Sum(nil))
	return nil
}

func (out *packWriter) flushBlock() error {
	if len(out.pending) == 0 {
		return nil
	}
	codec, payload := byte(codecRaw), out.pending
	out.compressed = out.encoder.EncodeAll(out.pending, out.compressed[:0])
	if len(out.compressed) < len(payload) {
		codec, payload = codecZstd, out.compressed
	}
	span, err := out.write(payload)
	if err != nil {
		return err
	}
	span.digest = sha256.Sum256(out.pending)
	out.blocks = append(out.blocks, blockRecord{artifactSpan: span, decoded: uint32(len(out.pending)), codec: codec}) //nolint:gosec // pending is bounded by BlockSize
	out.pending = out.pending[:0]
	return nil
}

func (out *packWriter) finish(entries []pathRecordEntry) (Descriptor, error) {
	if err := out.flushBlock(); err != nil {
		return Descriptor{}, err
	}
	paths, err := out.writePathPages(entries)
	if err != nil {
		return Descriptor{}, err
	}
	blocks, err := out.writeBlockPages()
	if err != nil {
		return Descriptor{}, err
	}
	root := encodeRoot(out.logical, len(out.blocks), paths, blocks)
	if len(root) > MaxRootSize {
		return Descriptor{}, errors.New("OFPD root index exceeds its size limit")
	}
	span, err := out.writeIndex(root)
	if err != nil {
		return Descriptor{}, err
	}
	descriptor := Descriptor{
		Size: int64(out.offset), RootOffset: int64(span.offset), //nolint:gosec // artifact is bounded by the format limits
		RootLength: len(root), RootDigest: span.digest,
	}
	if _, err := out.destination.Seek(0, io.SeekStart); err != nil {
		return Descriptor{}, err
	}
	out.offset = 0
	header := encodeHeader(descriptor)
	if _, err := out.write(header[:]); err != nil {
		return Descriptor{}, err
	}
	return descriptor, nil
}

func (out *packWriter) writePathPages(entries []pathRecordEntry) ([]pathPage, error) {
	var pages []pathPage
	data := make([]byte, 0, pathPageSize)
	for len(entries) > 0 {
		first := entries[0].path
		for len(entries) > 0 && len(data)+pathRecord+len(entries[0].path) <= pathPageSize {
			data = entries[0].appendTo(data)
			entries = entries[1:]
		}
		span, err := out.writeIndex(data)
		if err != nil {
			return nil, err
		}
		pages = append(pages, pathPage{first: first, artifactSpan: span})
		data = data[:0]
	}
	return pages, nil
}

func (out *packWriter) writeBlockPages() ([]artifactSpan, error) {
	var pages []artifactSpan
	data := make([]byte, 0, blockPageEntries*blockRecordSize)
	for records := range slices.Chunk(out.blocks, blockPageEntries) {
		for _, record := range records {
			data = record.appendTo(data)
		}
		span, err := out.writeIndex(data)
		if err != nil {
			return nil, err
		}
		pages = append(pages, span)
		data = data[:0]
	}
	return pages, nil
}
