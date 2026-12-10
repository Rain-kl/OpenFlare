// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"log"

	"github.com/Rain-kl/OpenFlare/internal/platform/bootstrap"
	"github.com/Rain-kl/OpenFlare/internal/router"
	"github.com/spf13/cobra"
)

var apiCmd = &cobra.Command{
	Use:   "api",
	Short: "wavelet API",
	Run: func(_ *cobra.Command, _ []string) {
		migrations := prepareServiceRuntime(bootstrap.RegisterAPI, bootstrap.Options{API: true})
		ctx, stop := serviceContext()
		defer stop()
		err := router.Serve(ctx, func() {
			printStartupBanner(startupState{
				mode:           "API",
				relationalDB:   migrations.relationalDB,
				clickHouseDB:   migrations.clickHouseDB,
				appUpgrade:     migrations.appUpgrade,
				listensForHTTP: true,
			})
		})
		shutdownBootstrap()
		if err != nil {
			log.Fatalf("[API] %v", err)
		}
	},
}
