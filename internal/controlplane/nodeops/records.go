// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package nodeops

import "github.com/Rain-kl/OpenFlare/internal/controlplane/nodeops/internal/store"

// StringSliceJSON persists a slice of strings as a JSON text array.
type StringSliceJSON = store.StringSliceJSON

// OpenFlarePingTask defines a scheduled latency probe.
type OpenFlarePingTask = store.OpenFlarePingTask // @name model.OpenFlarePingTask

// OpenFlareExecTask stores a remote command execution dispatch.
type OpenFlareExecTask = store.OpenFlareExecTask

// OpenFlareExecTaskResult stores per-node remote command execution output.
type OpenFlareExecTaskResult = store.OpenFlareExecTaskResult
