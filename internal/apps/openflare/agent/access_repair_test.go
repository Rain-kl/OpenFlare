// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAccessRepairSnapshot(t *testing.T) {
	const id = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const entry = `{"path":"/sample?one=1&two=2","future":"<>","host":"example.test","logged_at_unix":123}`
	const group = `{"batch_id":"` + id + `","issued_at":456,"entries":[{"id":340282366920938463463374607431768211455,"log":` + entry + `}]}`
	const wire = `{"batch_id":"` + id + `","issued_at":456,"logs":[` + entry + `]}`
	got, err := frozenAccessBatch([]byte("["+group+"]"), id)
	require.NoError(t, err)
	require.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte(wire))), got.Digest)
	require.Len(t, got.Logs, 1)
	for _, invalid := range []string{"[", "[]", "[" + group + "," + group + "]", `{"batch_id":"` + id + `"}`} {
		_, err = frozenAccessBatch([]byte(invalid), id)
		require.Error(t, err)
	}
}
