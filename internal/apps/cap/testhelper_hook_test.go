// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package cap

import "github.com/Rain-kl/OpenFlare/internal/testhelper"

func init() {
	testhelper.RegisterCleanup(ResetRuntimeSettingsForTest)
}
