// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package task

import (
	"testing"

	"github.com/hibiken/asynq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPermanentErrorSkipsRetryWithoutExposingAsynqMessage(t *testing.T) {
	err := PermanentError("  来源配置无效  ")

	require.ErrorIs(t, err, asynq.SkipRetry)
	assert.Equal(t, "来源配置无效", err.Error())
	assert.NotContains(t, err.Error(), asynq.SkipRetry.Error())
}

func TestPermanentErrorUsesSafeFallbackForBlankMessage(t *testing.T) {
	err := PermanentError("  ")

	require.ErrorIs(t, err, asynq.SkipRetry)
	require.Equal(t, defaultPermanentErrorMessage, err.Error())
}
