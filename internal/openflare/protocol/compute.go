// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package protocol

// ComputeExecutorCapability opts a registered Edge into compute assignments.
const ComputeExecutorCapability = "compute_executor_v1"

// ComputePreparationClaim starts a new executor attempt, fencing the previous one.
type ComputePreparationClaim struct {
	Revision        uint64  `json:"revision" binding:"required"`
	PreviousAttempt *uint64 `json:"previous_attempt" binding:"required"`
}

// ComputePreparationAttempt identifies the new attempt within the revision.
type ComputePreparationAttempt struct {
	Attempt uint64 `json:"attempt"`
}

// ComputeReadiness reports whether the claimed attempt can serve the deployment.
type ComputeReadiness struct {
	Revision uint64 `json:"revision" binding:"required"`
	Attempt  uint64 `json:"attempt" binding:"required"`
	Sequence uint64 `json:"sequence" binding:"required,max=9223372036854775807"`
	Ready    *bool  `json:"ready" binding:"required"`
}
