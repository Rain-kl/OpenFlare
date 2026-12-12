// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"

	"strings"
	"testing"

	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"

	"github.com/stretchr/testify/require"
)

func TestAccessHourProofFraming(t *testing.T) {
	p := hourPart{hourKey: hourKey{Sec: 3600, Node: "n", Host: "例"}, Origin: strings.Repeat("f", 32),
		Counters: [8]int64{1, 0, math.MaxInt64, 0, 1, 0, math.MaxInt64, 0}}
	h := sha256.New()
	require.NoError(t, hashHour(h, 1, p))
	// Original on-wire digest: one side byte, then big-endian 64-bit hour,
	// byte lengths with UTF-8 strings, and eight signed-range counters.
	require.Equal(t, "308491c5f64aab45c1e3fad34c5279f5473d884fa32e731f181868fadc585ab4", hex.EncodeToString(h.Sum(nil)))
	p.Counters[2] = -1
	require.Error(t, hashHour(sha256.New(), 1, p))
}

type hourFailureRows struct {
	chMockRows
	closeErr error
}

func (r *hourFailureRows) Close() error { return r.closeErr }

type hourFailureBatch struct {
	chMockBatch
	closeErr error
}

func (b *hourFailureBatch) Close() error { return b.closeErr }

func TestAccessHourCloseErrors(t *testing.T) {
	readErr := errors.New("read failed")
	closeErr := errors.New("close failed")
	batch := &hourFailureBatch{closeErr: closeErr}
	conn := &chMockConn{batch: batch, queryFn: func(context.Context, string, ...any) (driver.Rows, error) {
		return &hourFailureRows{chMockRows: chMockRows{err: readErr}, closeErr: closeErr}, nil
	}}
	db.SetChConnForTest(conn)
	t.Cleanup(func() { db.SetChConnForTest(nil) })
	store := &clickhouseLogStore{}
	ctx := t.Context()
	err := hourTotals(ctx, store, "", time.Time{}, false, nil)
	require.ErrorIs(t, err, readErr)
	require.ErrorIs(t, err, closeErr)
	_, err = identifyHourStore(ctx, store)
	require.ErrorIs(t, err, readErr)
	require.ErrorIs(t, err, closeErr)
	cursor := hourCursor{b: store}
	_, err = cursor.peek(ctx)
	require.ErrorIs(t, err, readErr)
	require.ErrorIs(t, err, closeErr)
	p := hourPart{Counters: [8]int64{1, 0, math.MaxInt64}}
	invalid := p
	invalid.Counters[2] = -1
	err = store.putCarry(ctx, []hourPart{p, invalid})
	require.ErrorContains(t, err, "negative access-hour counter")
	require.ErrorIs(t, err, closeErr)
	require.False(t, batch.sendCalled, "invalid data must not send any buffered prefix")
	err = store.putCarry(ctx, []hourPart{p})
	require.ErrorIs(t, err, closeErr)
	require.True(t, batch.sendCalled)
	require.Equal(t, uint64(math.MaxInt64), batch.rows[len(batch.rows)-1][6])
}
