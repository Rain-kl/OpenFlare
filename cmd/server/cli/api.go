// Copyright 2025 linux.do
// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package cli

import (
	"github.com/Rain-kl/Wavelet/internal/platform/bootstrap"
	"github.com/Rain-kl/Wavelet/internal/router"
	"github.com/spf13/cobra"
)

var apiCmd = &cobra.Command{
	Use:   "api",
	Short: "wavelet API",
	Run: func(_ *cobra.Command, _ []string) {
		migrations := prepareServiceRuntime(bootstrap.RegisterAPI, bootstrap.Options{API: true})
		router.Serve(func() {
			printStartupBanner(startupState{
				mode:           "API",
				relationalDB:   migrations.relationalDB,
				clickHouseDB:   migrations.clickHouseDB,
				listensForHTTP: true,
			})
		})
	},
}
