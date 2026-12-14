// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/platform/lifecycle"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/redis/go-redis/v9"
)

const (
	matrixVersionRedisKey      = "netquality:matrix_version"
	topologyVersionRedisKey    = "netquality:topology_version"
	versionInvalidationChannel = "netquality:version_invalidation"
	versionSubscribeTimeout    = 2 * time.Second
	versionRedisTTL            = 7 * 24 * time.Hour
	versionKindMatrix          = "matrix"
	versionKindTopology        = "topology"
	versionInstanceIDBytes     = 8
	versionTimeBase            = 36
)

// VersionTokens identifies the active shared versions of measured quality matrix and AS topology data.
type VersionTokens struct {
	Matrix   string
	Topology string
}

var (
	versionInstanceID = initVersionInstanceID()
	versionSeq        atomic.Uint64
	matrixBumpEpoch   atomic.Uint64
	topologyBumpEpoch atomic.Uint64
	versionMu         sync.Mutex
	versionState      atomic.Pointer[VersionTokens]
	versionShutdown   sync.Once
	versionListener   = db.NewPubSubListener(
		[]string{versionInvalidationChannel},
		versionSubscribeTimeout,
		handleVersionInvalidationMessage,
	)
)

func initVersionInstanceID() string {
	var raw [versionInstanceIDBytes]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return hex.EncodeToString(raw[:])
	}
	return strconv.FormatInt(time.Now().UnixNano(), versionTimeBase)
}

func nextVersionToken() string {
	return fmt.Sprintf("%s:%d", versionInstanceID, versionSeq.Add(1))
}

func handleVersionInvalidationMessage(_ context.Context, msg *redis.Message) {
	if msg == nil {
		return
	}
	sender, rest, ok := strings.Cut(strings.TrimSpace(msg.Payload), "|")
	if !ok || sender == "" || sender == versionInstanceID {
		return
	}
	kind, token, ok := strings.Cut(rest, "|")
	if !ok || token == "" {
		return
	}
	setLocalVersionToken(kind, token)
}

func setLocalVersionToken(kind, token string) {
	if token == "" {
		return
	}
	versionMu.Lock()
	cur := currentVersionTokensLocked()
	switch kind {
	case versionKindMatrix:
		cur.Matrix = token
	case versionKindTopology:
		cur.Topology = token
	default:
		versionMu.Unlock()
		return
	}
	versionState.Store(&cur)
	versionMu.Unlock()
}

func currentVersionTokensLocked() VersionTokens {
	if p := versionState.Load(); p != nil {
		return *p
	}
	return VersionTokens{}
}

func ensureVersionListener(ctx context.Context) {
	if db.Redis == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	versionListener.Ensure(ctx)
	versionShutdown.Do(func() {
		lifecycle.OnShutdownPhase("netquality version subscriber", lifecycle.PhaseInfra, func(context.Context) error {
			versionListener.Stop()
			return nil
		})
	})
}

// CurrentVersionTokens returns the process-local cached matrix and topology version tokens with zero I/O.
func CurrentVersionTokens() VersionTokens {
	if p := versionState.Load(); p != nil {
		return *p
	}
	return VersionTokens{}
}

// BumpMatrixVersion publishes a new shared version token for of_network_quality_matrix mutations.
func BumpMatrixVersion(ctx context.Context) {
	bumpVersion(ctx, versionKindMatrix, matrixVersionRedisKey)
}

// BumpTopologyVersion publishes a new shared version token for of_as_topology_edges mutations.
func BumpTopologyVersion(ctx context.Context) {
	bumpVersion(ctx, versionKindTopology, topologyVersionRedisKey)
}

func bumpVersion(ctx context.Context, kind, redisKey string) {
	switch kind {
	case versionKindMatrix:
		matrixBumpEpoch.Add(1)
	case versionKindTopology:
		topologyBumpEpoch.Add(1)
	}
	token := nextVersionToken()
	setLocalVersionToken(kind, token)

	client := db.Redis
	if client == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ensureVersionListener(ctx)

	if err := client.Set(ctx, db.PrefixedKey(redisKey), token, versionRedisTTL).Err(); err != nil {
		logger.WarnF(ctx, "[NetQuality] failed to persist %s version token: %v", kind, err)
	}
	payload := versionInstanceID + "|" + kind + "|" + token
	if err := db.PublishInvalidation(ctx, versionInvalidationChannel, payload); err != nil {
		logger.WarnF(ctx, "[NetQuality] failed to publish %s version invalidation: %v", kind, err)
	}
}

// SyncVersionTokens synchronizes the local matrix and topology version tokens against Redis via MGET.
func SyncVersionTokens(ctx context.Context) VersionTokens {
	client := db.Redis
	if client == nil {
		return CurrentVersionTokens()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ensureVersionListener(ctx)

	matEpochBefore := matrixBumpEpoch.Load()
	topoEpochBefore := topologyBumpEpoch.Load()
	vals, err := client.MGet(ctx, db.PrefixedKey(matrixVersionRedisKey), db.PrefixedKey(topologyVersionRedisKey)).Result()
	if err != nil {
		logger.WarnF(ctx, "[NetQuality] MGet version tokens warning: %v", err)
		return CurrentVersionTokens()
	}

	var rawMatrix, rawTopo any
	if len(vals) > 0 {
		rawMatrix = vals[0]
	}
	if len(vals) > 1 {
		rawTopo = vals[1]
	}
	matrixTok := resolveSyncedToken(ctx, client, rawMatrix, matrixVersionRedisKey)
	topoTok := resolveSyncedToken(ctx, client, rawTopo, topologyVersionRedisKey)

	versionMu.Lock()
	cur := currentVersionTokensLocked()
	if matrixTok != "" && (matrixBumpEpoch.Load() == matEpochBefore || cur.Matrix == "") {
		cur.Matrix = matrixTok
	}
	if topoTok != "" && (topologyBumpEpoch.Load() == topoEpochBefore || cur.Topology == "") {
		cur.Topology = topoTok
	}
	versionState.Store(&cur)
	versionMu.Unlock()
	return cur
}

func resolveSyncedToken(ctx context.Context, client redis.UniversalClient, raw any, redisKey string) string {
	switch v := raw.(type) {
	case string:
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	case []byte:
		if trimmed := strings.TrimSpace(string(v)); trimmed != "" {
			return trimmed
		}
	}

	candidate := nextVersionToken()
	prefixed := db.PrefixedKey(redisKey)
	ok, err := client.SetNX(ctx, prefixed, candidate, versionRedisTTL).Result()
	if err != nil {
		logger.WarnF(ctx, "[NetQuality] SetNX version token (%s) warning: %v", redisKey, err)
		return candidate
	}
	if ok {
		return candidate
	}
	existing, getErr := client.Get(ctx, prefixed).Result()
	if getErr == nil && strings.TrimSpace(existing) != "" {
		return strings.TrimSpace(existing)
	}
	return candidate
}

// ResetVersionStateForTest stops the Redis Pub/Sub listener and clears local version tokens.
func ResetVersionStateForTest() {
	versionListener.Stop()
	versionMu.Lock()
	versionState.Store(nil)
	versionMu.Unlock()
}
