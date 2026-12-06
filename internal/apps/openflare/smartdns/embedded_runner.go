// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	cpdns "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/smartdns"
	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/platform/lifecycle"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	embeddedGoVersion     = "embedded-go"
	subprocessMaxBackoff  = 30 * time.Second
	embeddedTokenFilePerm = 0o600
)

// StartEmbeddedRunner boots the local authoritative SmartDNS worker (Rust binary subprocess when configured,
// falling back seamlessly to the built-in pure-Go miekg/dns server).
func StartEmbeddedRunner(ctx context.Context) {
	if config.Config == nil || !config.Config.SmartDNS.Enabled {
		return
	}
	settings := readSmartDNSSettingsMap(ctx)
	if !settings.Enabled {
		logger.InfoF(ctx, "[SmartDNS] disabled via system setting, embedded runner skipped")
		return
	}

	listenAddr := strings.TrimSpace(config.Config.SmartDNS.ListenAddr)
	if listenAddr == "" {
		listenAddr = cpdns.DefaultListenAddr
	}
	embeddedName := strings.TrimSpace(config.Config.SmartDNS.EmbeddedName)
	if embeddedName == "" {
		embeddedName = "Embedded SmartDNS"
	}

	inst, err := cpdns.EnsureEmbeddedInstance(ctx, embeddedName, listenAddr)
	if err != nil {
		logger.ErrorF(ctx, "[SmartDNS] register embedded instance failed: %v", err)
		return
	}

	binaryPath := strings.TrimSpace(config.Config.SmartDNS.BinaryPath)
	if binaryPath != "" {
		if info, statErr := os.Stat(binaryPath); statErr == nil && !info.IsDir() {
			startRustSubprocessSupervisor(ctx, binaryPath, inst, listenAddr)
			return
		}
		logger.WarnF(ctx, "[SmartDNS] configured binary %q not found, falling back to embedded Go DNS", binaryPath)
	}

	srv := NewEmbeddedGoDNSServer(listenAddr, defaultSnapshotManager)
	if err := srv.Start(ctx); err != nil {
		logger.ErrorF(ctx, "[SmartDNS] failed to start embedded Go DNS on %s: %v", listenAddr, err)
		if reportErr := cpdns.RecordEmbeddedFailure(ctx, err); reportErr != nil {
			logger.WarnF(ctx, "[SmartDNS] could not save embedded DNS startup failure: %v", reportErr)
		}
		return
	}

	if reportErr := cpdns.RecordEmbeddedStarted(ctx, srv.Addr(), embeddedGoVersion); reportErr != nil {
		logger.WarnF(ctx, "[SmartDNS] could not save embedded DNS listener: %v", reportErr)
	}
	lifecycle.OnShutdown("smartdns embedded go server", srv.Stop)
	logger.InfoF(ctx, "[SmartDNS] embedded Go DNS listening on %s", srv.Addr())
}

func startRustSubprocessSupervisor(ctx context.Context, binaryPath string, inst cpdns.EmbeddedCredentials, listenAddr string) {
	tokenDir, err := os.MkdirTemp("", "openflare-dns-token-*")
	if err != nil {
		logger.ErrorF(ctx, "[SmartDNS] create token directory failed: %v", err)
		return
	}
	tokenFile := filepath.Join(tokenDir, "instance-token")
	if err := os.WriteFile(tokenFile, []byte(inst.AccessToken), embeddedTokenFilePerm); err != nil {
		_ = os.RemoveAll(tokenDir)
		logger.ErrorF(ctx, "[SmartDNS] write token file failed: %v", err)
		return
	}

	subCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	lifecycle.OnShutdown("smartdns rust subprocess", func(context.Context) error {
		cancel()
		_ = os.RemoveAll(tokenDir)
		return nil
	})

	controllerAddr := strings.TrimSpace(config.Config.App.Addr)
	if strings.HasPrefix(controllerAddr, ":") {
		controllerAddr = "127.0.0.1" + controllerAddr
	}
	controllerURL := "http://" + controllerAddr

	go func() {
		backoff := time.Second
		for {
			if subCtx.Err() != nil {
				return
			}
			cmd := exec.CommandContext( //nolint:gosec // operator-configured local binary path
				subCtx,
				binaryPath,
				"serve",
				"--controller-url", controllerURL,
				"--instance-id", inst.InstanceID,
				"--token-file", tokenFile,
				"--token-type", "instance",
				"--listen", listenAddr,
			)
			logger.InfoF(subCtx, "[SmartDNS] starting openflare-dns subprocess %q on %s", binaryPath, listenAddr)
			err := cmd.Run()
			if subCtx.Err() != nil {
				return
			}
			if err != nil {
				logger.WarnF(subCtx, "[SmartDNS] openflare-dns exited unexpectedly (%v); restarting in %s", err, backoff)
				if reportErr := cpdns.RecordEmbeddedFailure(subCtx, err); reportErr != nil {
					logger.WarnF(subCtx, "[SmartDNS] could not save DNS subprocess failure: %v", reportErr)
				}
			}
			select {
			case <-subCtx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < subprocessMaxBackoff {
				backoff *= 2
			}
		}
	}()
}
