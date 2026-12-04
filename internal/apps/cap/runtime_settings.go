// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package cap

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	infrasettings "github.com/Rain-kl/OpenFlare/internal/infra/settings"
	"github.com/Rain-kl/OpenFlare/internal/model"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"github.com/Rain-kl/OpenFlare/pkg/util"
)

const (
	defaultChallengeCount      = 1
	defaultChallengeSize       = 32
	defaultChallengeDifficulty = 4
	defaultChallengeTTL        = 10 * time.Minute
	defaultTokenTTL            = 20 * time.Minute
	invalidationSubscribeGrace = 2 * time.Second
)

// RuntimeSettings is the parsed CAPTCHA runtime configuration loaded from system_configs.
type RuntimeSettings struct {
	LoginEnabled        bool
	ChallengeCount      int
	ChallengeSize       int
	ChallengeDifficulty int
	ChallengeTTL        time.Duration
	TokenTTL            time.Duration
}

var runtimeConfigKeys = []string{
	model.ConfigKeyCapLoginEnabled,
	model.ConfigKeyCapChallengeCount,
	model.ConfigKeyCapChallengeSize,
	model.ConfigKeyCapChallengeDifficulty,
	model.ConfigKeyCapChallengeTTL,
	model.ConfigKeyCapTokenTTL,
}

var runtimeConfigKeySet = func() map[string]struct{} {
	set := make(map[string]struct{}, len(runtimeConfigKeys))
	for _, key := range runtimeConfigKeys {
		set[key] = struct{}{}
	}
	return set
}()

type runtimeSettingsStore struct {
	snapshot       atomic.Pointer[RuntimeSettings]
	loadGroup      singleflight.Group
	listenerMu     sync.Mutex
	listenerOnce   sync.Once
	listenerCancel context.CancelFunc
	listenerDone   chan struct{}
}

var settingsStore = &runtimeSettingsStore{}

// IsRuntimeConfigKey reports whether a system config key affects CAPTCHA runtime settings.
func IsRuntimeConfigKey(key string) bool {
	_, ok := runtimeConfigKeySet[key]
	return ok
}

// CurrentSettings returns the cached CAPTCHA runtime settings snapshot.
func CurrentSettings(ctx context.Context) (RuntimeSettings, error) {
	return settingsStore.current(ctx)
}

// ProtectionEnabled reports whether CAPTCHA verification is required for protected routes.
func ProtectionEnabled(ctx context.Context) bool {
	settings, err := CurrentSettings(ctx)
	if err != nil {
		return false
	}
	return settings.LoginEnabled
}

// InvalidateRuntimeSettings drops the in-process CAPTCHA settings snapshot.
func InvalidateRuntimeSettings() {
	settingsStore.snapshot.Store(nil)
}

// StopRuntimeSettingsListener stops the Redis Pub/Sub invalidation listener and resets its sync.Once guard.
func StopRuntimeSettingsListener() {
	settingsStore.stopInvalidationListener()
}

// ResetRuntimeSettingsForTest stops the listener and clears the CAPTCHA runtime snapshot.
func ResetRuntimeSettingsForTest() {
	StopRuntimeSettingsListener()
	InvalidateRuntimeSettings()
}

// InstallTestRuntimeSettings installs a fixed snapshot for unit tests.
func InstallTestRuntimeSettings(settings RuntimeSettings) func() {
	snapshot := settings
	settingsStore.snapshot.Store(&snapshot)
	return InvalidateRuntimeSettings
}

func (s *runtimeSettingsStore) current(ctx context.Context) (RuntimeSettings, error) {
	s.ensureInvalidationListener()

	if snapshot := s.snapshot.Load(); snapshot != nil {
		return *snapshot, nil
	}

	loaded, err, _ := s.loadGroup.Do("cap-runtime-settings", func() (any, error) {
		if snapshot := s.snapshot.Load(); snapshot != nil {
			return *snapshot, nil
		}

		settings, loadErr := loadRuntimeSettings(ctx)
		if loadErr != nil {
			return RuntimeSettings{}, loadErr
		}

		s.snapshot.Store(&settings)
		return settings, nil
	})
	if err != nil {
		return RuntimeSettings{}, err
	}

	settings, ok := loaded.(RuntimeSettings)
	if !ok {
		return RuntimeSettings{}, errors.New("cap runtime settings loader returned unexpected type")
	}
	return settings, nil
}

func loadRuntimeSettings(ctx context.Context) (RuntimeSettings, error) {
	configs, err := infrasettings.ListSystemConfigsByKeys(ctx, runtimeConfigKeys)
	if err != nil {
		return RuntimeSettings{}, err
	}
	return parseRuntimeSettings(configs), nil
}

func parseRuntimeSettings(configs map[string]model.SystemConfig) RuntimeSettings {
	settings := RuntimeSettings{
		ChallengeCount:      defaultChallengeCount,
		ChallengeSize:       defaultChallengeSize,
		ChallengeDifficulty: defaultChallengeDifficulty,
		ChallengeTTL:        defaultChallengeTTL,
		TokenTTL:            defaultTokenTTL,
	}

	if sc, ok := configs[model.ConfigKeyCapLoginEnabled]; ok {
		if enabled, err := strconv.ParseBool(sc.Value); err == nil {
			settings.LoginEnabled = enabled
		}
	}
	parsePositiveInt(configs, model.ConfigKeyCapChallengeCount, &settings.ChallengeCount)
	parsePositiveInt(configs, model.ConfigKeyCapChallengeSize, &settings.ChallengeSize)
	parsePositiveInt(configs, model.ConfigKeyCapChallengeDifficulty, &settings.ChallengeDifficulty)
	parsePositiveSeconds(configs, model.ConfigKeyCapChallengeTTL, &settings.ChallengeTTL)
	parsePositiveSeconds(configs, model.ConfigKeyCapTokenTTL, &settings.TokenTTL)

	return settings
}

func parsePositiveInt(configs map[string]model.SystemConfig, key string, dst *int) {
	sc, ok := configs[key]
	if !ok {
		return
	}
	if v, err := strconv.Atoi(sc.Value); err == nil && v > 0 {
		*dst = v
	}
}

func parsePositiveSeconds(configs map[string]model.SystemConfig, key string, dst *time.Duration) {
	var seconds int
	parsePositiveInt(configs, key, &seconds)
	if seconds > 0 {
		*dst = time.Duration(seconds) * time.Second
	}
}

func (s *runtimeSettingsStore) ensureInvalidationListener() {
	if db.Redis == nil {
		return
	}
	s.listenerOnce.Do(s.startInvalidationListener)
}

func (s *runtimeSettingsStore) startInvalidationListener() {
	redisClient := db.Redis
	if redisClient == nil {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	pubsub := redisClient.Subscribe(ctx, infrasettings.SystemConfigInvalidationChannel)
	subCtx, subCancel := context.WithTimeout(ctx, invalidationSubscribeGrace)
	_, subErr := pubsub.Receive(subCtx)
	subCancel()
	if subErr != nil {
		logger.WarnF(ctx, "[Cap] subscribe runtime settings invalidation failed: %v", subErr)
		cancel()
		_ = pubsub.Close()
		return
	}

	done := make(chan struct{})
	s.listenerMu.Lock()
	s.listenerCancel = cancel
	s.listenerDone = done
	s.listenerMu.Unlock()

	util.Go(func() {
		defer cancel()
		defer close(done)
		defer func() {
			_ = pubsub.Close()
		}()

		util.Go(func() {
			<-ctx.Done()
			_ = pubsub.Close()
		})

		for msg := range pubsub.Channel() {
			var payload struct {
				Key string `json:"key"`
			}
			if err := json.Unmarshal([]byte(msg.Payload), &payload); err != nil {
				InvalidateRuntimeSettings()
				continue
			}
			if payload.Key == "" || payload.Key == "*" || IsRuntimeConfigKey(payload.Key) {
				InvalidateRuntimeSettings()
			}
		}
	})
}

func (s *runtimeSettingsStore) stopInvalidationListener() {
	s.listenerMu.Lock()
	cancel := s.listenerCancel
	done := s.listenerDone
	s.listenerCancel = nil
	s.listenerDone = nil
	s.listenerOnce = sync.Once{}
	s.listenerMu.Unlock()

	if cancel != nil {
		cancel()
		if done != nil {
			<-done
		}
	}
}
