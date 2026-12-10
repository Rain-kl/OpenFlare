// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"
	"log"
	"runtime"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/infra/config"
	"github.com/Rain-kl/OpenFlare/internal/infra/persistence/migrator"
	"github.com/Rain-kl/OpenFlare/internal/platform/buildinfo"
	"github.com/Rain-kl/OpenFlare/internal/platform/upgrade"
)

type startupState struct {
	mode           string
	relationalDB   migrator.Report
	clickHouseDB   migrator.Report
	appUpgrade     upgrade.ReconcileReport
	listensForHTTP bool
}

func printStartupBanner(state startupState) {
	log.Print(formatStartupBanner(state))
}

func formatStartupBanner(state startupState) string {
	lines := []string{
		"",
		"   ____                   ________               ",
		"  / __ \\____  ___  ____  / ____/ /___ _________  ",
		" / / / / __ \\/ _ \\/ __ \\/ /_  / / __ `/ ___/ _ \\",
		"/ /_/ / /_/ /  __/ / / / __/ / / /_/ / /  /  __/",
		"\\____/ .___/\\___/_/ /_/_/   /_/\\__,_/_/   \\___/ ",
		"      /_/                                         ",
		" OpenFlare " + buildinfo.Version,
		"",
		" Environment: " + config.Config.App.Env,
		fmt.Sprintf(" Runtime:     %s/%s (%s)", runtime.GOOS, runtime.GOARCH, runtime.Version()),
		" Build time:  " + buildTime(),
		" Database:    " + formatMigration(state.relationalDB),
		" Analytics:   " + formatMigration(state.clickHouseDB),
	}
	if len(state.appUpgrade.AppliedVersions) > 0 {
		lines = append(lines, " Upgraded:    "+strings.Join(state.appUpgrade.AppliedVersions, " -> "))
	}
	if state.listensForHTTP {
		lines = append(lines, " Listening:   http://"+config.Config.App.Addr)
	}
	if config.Config != nil && config.Config.DemoMode {
		lines = append(lines, " Demo Mode:   enabled (read-only whitelist)")
	}
	lines = append(lines, " Mode:        "+state.mode, "")
	return strings.Join(lines, "\n")
}

func buildTime() string {
	if buildinfo.BuildTime == "" {
		return "development build"
	}
	return buildinfo.BuildTime
}

func formatMigration(report migrator.Report) string {
	if !report.Enabled {
		return "disabled"
	}
	state := "up to date"
	if report.Applied {
		state = "upgraded"
	}
	return fmt.Sprintf("%s (version %d, %s)", report.Backend, report.Version, state)
}
