// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automationcontract

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Write idempotency headers and error codes shared between transports.
const (
	IdempotencyKeyHeader   = "Idempotency-Key"
	IdempotentReplayHeader = "X-OpenFlare-Idempotent-Replayed"
	IdempotencyInProgress  = "IDEMPOTENCY_IN_PROGRESS"
	OutcomeUnknown         = "OUTCOME_UNKNOWN"
)

var idempotencyKeyPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

// ValidIdempotencyKey checks the accepted header syntax.
func ValidIdempotencyKey(value string) bool {
	return idempotencyKeyPattern.MatchString(value)
}

// IdempotentRevision is distinct from the legacy revision so a server that
// ignores Idempotency-Key rejects the request before executing a write.
func IdempotentRevision(revision string) string { return "idempotency-v1:" + revision }

// FingerprintInput encodes validated arguments consistently across transports.
// JSON objects are normalized recursively without rounding their numbers.
func (operation Operation) FingerprintInput(input map[string]string) (string, error) {
	arguments := make(map[string]any, len(input))
	for _, param := range operation.Parameters {
		value, present := input[param.Name]
		if !present {
			continue
		}
		switch param.Schema["type"] {
		case SchemaArray, SchemaObject:
			decoder := json.NewDecoder(strings.NewReader(value))
			decoder.UseNumber()
			var arg any
			if err := decoder.Decode(&arg); err != nil {
				return "", err
			}
			arguments[param.Name] = arg
		default:
			arguments[param.Name] = value
		}
	}
	data, err := json.Marshal(arguments)
	return operation.Method + " " + operation.Path + "\n" + string(data), err
}
