// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package ofpd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

func TestBuildProvidesVerifiableRandomReads(t *testing.T) {
	big := bytes.Repeat([]byte("optimizable"), BlockSize/4)
	source := fstest.MapFS{
		"a.txt":       {Data: []byte("one")},
		"b.txt":       {Data: []byte("two")},
		"dir/big.txt": {Data: big},
		"dir/empty":   {},
	}
	path := filepath.Join(t.TempDir(), "deployment.ofpd")
	output, err := os.Create(path)
	require.NoError(t, err)
	defer func() { require.NoError(t, output.Close()) }()
	description, err := Build(context.Background(), output, source)
	require.NoError(t, err)
	data := make([]byte, description.Size)
	_, err = output.ReadAt(data, 0)
	require.NoError(t, err)
	require.Equal(t, "OFPD", string(data[:4]))
	require.EqualValues(t, description.RootOffset, littleEndian.Uint64(data[24:32]))
	root := data[description.RootOffset:]
	require.Equal(t, description.RootDigest, sha256.Sum256(root))
	require.EqualValues(t, 1, littleEndian.Uint32(root[12:16]))
	require.EqualValues(t, 1, littleEndian.Uint32(root[16:20]))

	paths := verifiedPage(t, data, root[20:])
	records := pathTable(t, paths)
	require.EqualValues(t, 0, records["a.txt"])
	require.EqualValues(t, 3, records["b.txt"])
	require.EqualValues(t, BlockSize, records["dir/big.txt"])

	blockPageRef := 20 + 44 + 2 + int(littleEndian.Uint16(root[64:66]))
	blocks := verifiedPage(t, data, root[blockPageRef:])
	reader, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
	require.NoError(t, err)
	defer reader.Close()
	var got []byte
	for i := blockRecordSize; i < len(blocks); i += blockRecordSize {
		got = append(got, decodeTestBlock(t, reader, data, blocks[i:i+blockRecordSize])...)
	}
	require.GreaterOrEqual(t, len(got), len(big))
	require.Equal(t, big, got[:len(big)])
	require.Equal(t, "onetwo", string(decodeTestBlock(t, reader, data, blocks[:blockRecordSize])[:6]))
}

func verifiedPage(t *testing.T, data, reference []byte) []byte {
	t.Helper()
	start := littleEndian.Uint64(reference)
	size := littleEndian.Uint32(reference[8:])
	page := data[start : start+uint64(size)]
	digest := sha256.Sum256(page)
	require.Equal(t, reference[12:44], digest[:])
	return page
}

func pathTable(t *testing.T, page []byte) map[string]uint64 {
	t.Helper()
	offsets := make(map[string]uint64)
	for len(page) != 0 {
		require.GreaterOrEqual(t, len(page), pathRecord)
		length := int(littleEndian.Uint16(page))
		offsets[string(page[pathRecord:pathRecord+length])] = littleEndian.Uint64(page[4:12])
		page = page[pathRecord+length:]
	}
	return offsets
}

func decodeTestBlock(t *testing.T, decoder *zstd.Decoder, data, record []byte) []byte {
	t.Helper()
	offset := littleEndian.Uint64(record)
	length := littleEndian.Uint32(record[8:12])
	encoded := data[offset : offset+uint64(length)]
	decoded := encoded
	if record[48] == codecZstd {
		var err error
		decoded, err = decoder.DecodeAll(encoded, nil)
		require.NoError(t, err)
	}
	require.EqualValues(t, littleEndian.Uint32(record[44:48]), len(decoded))
	digest := sha256.Sum256(decoded)
	require.Equal(t, record[12:44], digest[:])
	return decoded
}
