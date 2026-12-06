// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cap

import "github.com/Rain-kl/OpenFlare/internal/testhelper"

func init() {
	testhelper.RegisterCleanup(ResetRuntimeSettingsForTest)
}
