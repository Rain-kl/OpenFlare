// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"context"

	"github.com/Rain-kl/OpenFlare/internal/platform/bootstrap"
	"github.com/Rain-kl/OpenFlare/pkg/trace"
)

func runBootstrap(opts bootstrap.Options) {
	ctx, span := trace.Start(context.Background(), "bootstrap.Init")
	defer span.End()
	bootstrap.Init(ctx, opts)
}
