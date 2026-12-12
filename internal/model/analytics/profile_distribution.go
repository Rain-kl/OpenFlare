// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package analytics

// ProfileRank includes the distinct cardinality before the top-N limit.
type ProfileRank struct {
	Value          string
	Hits           int64
	DistinctValues int64
}
