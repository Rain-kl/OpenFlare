// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

// Package model holds shared platform data definitions and validation constants.
package model

// Domain validation messages used by model.Validate and other no-IO rules.
const (
	errTemplateKeyRequired     = "Template identifier must not be empty"
	errTemplateNameRequired    = "Template name must not be empty"
	errTemplateContentRequired = "Template content must not be empty"
)
