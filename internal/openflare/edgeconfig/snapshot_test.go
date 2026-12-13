// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package edgeconfig

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPublishedSnapshotPreservesRawFieldsAndLimitsKeyScope(t *testing.T) {
	const snapshot = `{"revision":1e3,"routes":[` +
		`{"enabled":true,"domain_cert_ids":[1]},` +
		`{"enabled":true,"enable_https":true,"domain_cert_ids":[0,2,2]},` +
		`{"enabled":false,"enable_https":true,"domain_cert_ids":[3]}]}`
	const files = `[
		{"path":"1.crt","content":"one"},
		{"path":"2.crt","content":"previous"},
		{"path":"2.crt","content":" two\n"},
		{"path":"2.key","content":"unused"}
	]`

	body, err := Encode(snapshot, files)
	require.NoError(t, err)
	var envelope Envelope
	require.NoError(t, json.Unmarshal([]byte(body), &envelope))
	require.Equal(t, snapshot, string(envelope.Snapshot))
	require.NotContains(t, body, "unused")
	require.Equal(t, map[string]CertificateAsset{
		"1": {CertPEM: "one\n", CertSHA256: CertificatePEMDigest("one")},
		"2": {CertPEM: "two\n", CertSHA256: CertificatePEMDigest("two")},
	}, envelope.Assets.Certificates)

	// A published certificate is not by itself permission to fetch the key.
	allowed, err := ActiveCertificateDigests(snapshot, files)
	require.NoError(t, err)
	require.Equal(t, map[uint]string{2: CertificatePEMDigest("two")}, allowed)
}
