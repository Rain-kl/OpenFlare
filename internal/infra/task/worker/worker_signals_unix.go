// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only
//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package worker

import (
	"os"
	"os/signal"
	"syscall"
)

func workerDrainSignals() (<-chan os.Signal, func()) {
	drain := make(chan os.Signal, 1)
	signal.Notify(drain, syscall.SIGTSTP)
	return drain, func() { signal.Stop(drain) }
}
