// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only
//go:build !(aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris)

package worker

import "os"

// Platforms without SIGTSTP still terminate via the service context.
func workerDrainSignals() (<-chan os.Signal, func()) { return nil, func() {} }
