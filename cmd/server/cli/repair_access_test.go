// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Rain-kl/OpenFlare/internal/repository/logstore"
	"github.com/stretchr/testify/require"
)

func TestAccessRepairCLI(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access-logs.inflight.json")
	require.NoError(t, os.WriteFile(path, []byte("[]"), 0o600))
	data, err := readRepairSnapshot(path)
	require.NoError(t, err)
	require.Equal(t, "[]", string(data))
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Symlink(path, path+".link"))
		_, err = readRepairSnapshot(path + ".link")
		require.Error(t, err)
		require.NoError(t, os.Chmod(path, 0o640)) //nolint:gosec // verify rejection of an overly broad test-file mode
		_, err = readRepairSnapshot(path)
		require.Error(t, err)
	}
	for _, args := range [][]string{{"--writers-stopped"}, {"--apply", strings.Repeat("a", 64)}, {"--apply", "invalid", "--writers-stopped"}} {
		cmd := newRepairAccessCommand()
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		cmd.SetArgs(append([]string{"--snapshot", path, "--node-id", "test", "--batch-id", strings.Repeat("a", 32)}, args...))
		require.ErrorContains(t, cmd.Execute(), "writing requires")
	}
	require.NotContains(t, safeRepairFailure(errors.New("private test data")).Error(), "private test data")
	require.ErrorIs(t, safeRepairFailure(fmt.Errorf("private test data: %w", logstore.ErrDeliveryConflict)), logstore.ErrDeliveryConflict)
}
