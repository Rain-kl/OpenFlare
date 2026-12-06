// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package tasks hosts shared OpenFlare background job logic, task metadata, and handlers.
//
// Scheduled execution is handled by the Wavelet Asynq task framework and registered
// via bootstrap.RegisterTasks().
package tasks
