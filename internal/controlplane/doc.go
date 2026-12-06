// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package controlplane houses OpenFlare's modular-monolith control-plane domains.
// Each module exposes use cases and minimal read projections at its package root while
// keeping GORM models and SQL persistence isolated inside internal/store.
package controlplane
