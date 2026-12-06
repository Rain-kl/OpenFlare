// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package objectstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// ErrRangeUnsupported indicates that the backend has no native random reads.
var ErrRangeUnsupported = errors.New("storage backend does not support random reads")

// ByteRange describes an exact interval in an immutable object of a known size.
type ByteRange struct {
	Offset int64
	Length int64
	Size   int64
}

func (r ByteRange) requestHeader() string {
	return "bytes=" + strconv.FormatInt(r.Offset, 10) + "-" + strconv.FormatInt(r.Offset+r.Length-1, 10)
}

func (r ByteRange) contentRange() string {
	return fmt.Sprintf("bytes %d-%d/%d", r.Offset, r.Offset+r.Length-1, r.Size)
}

type rangeBackend interface {
	getRange(context.Context, string, ByteRange) (*Object, error)
}

// GetRange refuses a backend that cannot read an exact interval efficiently.
func GetRange(ctx context.Context, backend Backend, key string, span ByteRange) (*Object, error) {
	if span.Offset < 0 || span.Length <= 0 || span.Size <= span.Offset || span.Length > span.Size-span.Offset {
		return nil, errors.New("invalid storage byte interval")
	}
	reader, ok := backend.(rangeBackend)
	if !ok {
		return nil, ErrRangeUnsupported
	}
	return reader.getRange(ctx, key, span)
}

type sectionBody struct {
	io.Reader
	io.Closer
}
