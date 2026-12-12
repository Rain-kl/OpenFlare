// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package logwriter

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/idgen"
	m "github.com/Rain-kl/OpenFlare/internal/model/analytics"
	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/klauspost/compress/s2"
	"github.com/redis/go-redis/v9"
)

const (
	accessGroup          = "request-writers-v1"
	accessBatchLimit     = logstore.MaxAccessBatchItems
	accessBatchBytes     = 256 << 10
	accessDecodedBytes   = 8 << 20
	accessStreamCapacity = 512 // at most 128 MiB of payload, excluding stream overhead
	accessClaimDelay     = time.Minute
	accessCleanupPage    = 64
)

var (
	// ErrAccessStreamFull applies backpressure without trimming pending or unread requests.
	ErrAccessStreamFull = errors.New("access stream at capacity")
	// ErrAccessBatchSize signals that the producer should split a batch.
	ErrAccessBatchSize = errors.New("access stream batch size outside limits")
	errAccessGap       = errors.New("pending access stream payload was removed externally")
)

// This is the only enqueue mutation. A separate dedup hash updated in the
// same script could be left inconsistent after an ACL or resource failure.
var addAccessBatch = redis.NewScript(`
if redis.call('XLEN',KEYS[1]) >= tonumber(ARGV[1]) then return 0 end
redis.call('XADD',KEYS[1],'*','v1',ARGV[2])
return 1`)

// The database callback completed before this script. Record the cleanup
// intent BEFORE XACK. Lua errors do not roll back earlier commands. If XACK
// or XDEL fails, the intent is durable and replay never needs the payload.
var acknowledgeAccessBatch = redis.NewScript(`
if #redis.call('XPENDING',KEYS[1],ARGV[1],ARGV[2],ARGV[2],1) == 0 then return 0 end
redis.call('SADD',KEYS[2],ARGV[2])
return redis.call('XACK',KEYS[1],ARGV[1],ARGV[2])`)

var cleanAccessBatches = redis.NewScript(`
local ids=redis.call('SRANDMEMBER',KEYS[2],tonumber(ARGV[2]))
if #ids > 0 then
  redis.call('XACK',KEYS[1],ARGV[1],unpack(ids))
  redis.call('XDEL',KEYS[1],unpack(ids))
  redis.call('SREM',KEYS[2],unpack(ids))
end
return #ids`)

// AccessStream is an encrypted, bounded queue. One receiver owns its claim
// cursor; producers may share the same instance. Publishing is NOT a DB ACK.
type AccessStream struct {
	client   redis.UniversalClient
	key      string
	seal     cipher.AEAD
	cursor   string
	capacity int
	minIdle  time.Duration
}

// NewAccessStream attaches to the server's existing client. The domain-separated
// key prevents a ciphertext from being opened by a different queue or credential API.
func NewAccessStream(ctx context.Context, client redis.UniversalClient, secret string) (*AccessStream, error) {
	if client == nil || strings.TrimSpace(secret) == "" {
		return nil, errors.New("access stream requires configured storage and session secret")
	}
	name := db.AccessStreamKey()
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, name, sha256.Size)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	q := &AccessStream{client: client, key: name, seal: aead, cursor: "0-0", capacity: accessStreamCapacity, minIdle: accessClaimDelay}
	if err := client.XGroupCreateMkStream(ctx, name, accessGroup, "0").Err(); err != nil && !redis.HasErrorPrefix(err, "BUSYGROUP") {
		return nil, err
	}
	if err := q.Recover(ctx); err != nil {
		return nil, err
	}
	return q, nil
}

type accessMessage struct {
	Delivery logstore.AccessDelivery
	Rows     []m.NodeAccessLog
}

// Publish appends one complete batch. No oversized record, unread message or
// slow consumer is ever evicted by admission control.
func (q *AccessStream) Publish(ctx context.Context, d logstore.AccessDelivery, rows []m.NodeAccessLog) error {
	if len(rows) == 0 || len(rows) > accessBatchLimit || d.ItemCount != len(rows) {
		return ErrAccessBatchSize
	}
	for i := range rows {
		if rows[i].ID == 0 {
			rows[i].ID = idgen.NextUint64ID()
		}
	}
	payload, err := json.Marshal(accessMessage{Delivery: d, Rows: rows})
	if err != nil {
		return err
	}
	if len(payload) > accessDecodedBytes {
		return ErrAccessBatchSize
	}
	payload = s2.Encode(nil, payload)
	if len(payload)+q.seal.Overhead() > accessBatchBytes {
		return ErrAccessBatchSize
	}
	data := q.seal.Seal(nil, nil, payload, nil) // #nosec G407 -- NewGCMWithRandomNonce generates and prepends a fresh nonce.
	added, err := addAccessBatch.Run(ctx, q.client, []string{q.key}, q.capacity, data).Int()
	if err != nil {
		return err
	}
	if added == 0 {
		return ErrAccessStreamFull
	}
	return nil
}

func (q *AccessStream) keys() []string { return []string{q.key, q.key + ":committed"} }

// Recover only reclaims committed entries. It can run before resuming a worker
// after a crash between XACK and XDEL, including on Valkey 8.0.
func (q *AccessStream) Recover(ctx context.Context) error {
	for scanned := 0; scanned < q.capacity; scanned += accessCleanupPage {
		n, err := cleanAccessBatches.Run(ctx, q.client, q.keys(), accessGroup, accessCleanupPage).Int()
		if err != nil {
			return err
		}
		if n < accessCleanupPage {
			return nil
		}
	}
	return nil
}

func (q *AccessStream) next(ctx context.Context, consumer string) (*redis.XMessage, error) {
	claimed, cursor, removed, err := q.client.XAutoClaimWithDeleted(ctx, &redis.XAutoClaimArgs{
		Stream: q.key, Group: accessGroup, Consumer: consumer, MinIdle: q.minIdle, Start: q.cursor, Count: 1,
	}).Result()
	if err != nil {
		return nil, err
	}
	q.cursor = cursor
	if len(removed) != 0 {
		return nil, errAccessGap
	}
	if len(claimed) > 0 {
		return &claimed[0], nil
	}
	streams, err := q.client.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group: accessGroup, Consumer: consumer, Streams: []string{q.key, ">"}, Count: 1, Block: -1,
	}).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(streams) == 0 || len(streams[0].Messages) == 0 {
		return nil, nil
	}
	return &streams[0].Messages[0], nil
}

func (q *AccessStream) decode(msg *redis.XMessage) (accessMessage, error) {
	var out accessMessage
	raw, ok := msg.Values["v1"].(string)
	if !ok || len(raw) > accessBatchBytes {
		return out, ErrAccessBatchSize
	}
	compressed, err := q.seal.Open(nil, nil, []byte(raw), nil)
	if err != nil {
		return out, err
	}
	size, err := s2.DecodedLen(compressed)
	if err != nil || size > accessDecodedBytes {
		return out, ErrAccessBatchSize
	}
	data, err := s2.Decode(nil, compressed)
	if err != nil {
		return out, err
	}
	if err = json.Unmarshal(data, &out); err != nil {
		return out, err
	}
	if len(out.Rows) == 0 || len(out.Rows) > accessBatchLimit || len(out.Rows) != out.Delivery.ItemCount {
		return out, ErrAccessBatchSize
	}
	return out, nil
}

// ConsumeOne acknowledges only a committed database receipt. A crash after
// commit and before XACK leaves a claimable duplicate, not a second write.
func (q *AccessStream) ConsumeOne(ctx context.Context, consumer string) (bool, error) {
	if err := q.Recover(ctx); err != nil {
		return false, err
	}
	msg, err := q.next(ctx, consumer)
	if err != nil || msg == nil {
		return false, err
	}
	item, err := q.decode(msg)
	if err != nil {
		return false, err
	}
	if err := logstore.CommitAccessDelivery(ctx, item.Delivery, item.Rows); err != nil {
		return false, err
	}
	if err := acknowledgeAccessBatch.Run(ctx, q.client, q.keys(), accessGroup, msg.ID).Err(); err != nil {
		return true, err
	}
	return true, q.Recover(ctx)
}
