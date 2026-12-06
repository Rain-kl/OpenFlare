// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cloudflare

import "testing"

func TestSyncMemberTaskHandlerRejectsTrailingJSONContent(t *testing.T) {
	handler := &SyncMemberTaskHandler{}
	for _, payload := range [][]byte{
		[]byte(`{"member_id":7} {}`),
		[]byte(`{"member_id":7}}`),
		[]byte(`{"member_id":7}]`),
	} {
		if normalized, err := handler.ValidatePayload(payload); err == nil {
			t.Errorf("ValidatePayload(%s) = %s, nil; want non-nil error", payload, normalized)
		}
	}
}
