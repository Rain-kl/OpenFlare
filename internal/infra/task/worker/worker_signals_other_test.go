// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only
//go:build !(aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris)

package worker

import "testing"

func TestNoSIGTSTPOnUnsupportedPlatforms(t *testing.T) {
	signals, stop := workerDrainSignals()
	defer stop()
	if signals != nil {
		t.Fatal("unexpected unsupported SIGTSTP registration")
	}
}
