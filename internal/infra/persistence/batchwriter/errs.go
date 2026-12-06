// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package batchwriter

import "errors"

var errNilFlushFunc = errors.New("batchwriter: flush func is required")
