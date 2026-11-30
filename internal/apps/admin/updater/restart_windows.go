//go:build windows

// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package updater

import (
	"context"
	"errors"
)

func replaceAndRestart(_ context.Context, _, _ string) error {
	return errors.New(errAutomaticUpgradeBlocked)
}
