// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package waf

import (
	"context"
	"errors"
	"fmt"
	"regexp/syntax"
	"strings"
	"unicode"
	"unicode/utf8"

	cpsecurity "github.com/Rain-kl/OpenFlare/internal/controlplane/security"
	"github.com/Rain-kl/OpenFlare/internal/openflare/edgeconfig"
	"github.com/Rain-kl/OpenFlare/internal/openflare/routeidentity"
)

const (
	whitelistRegexMatch  = "regex"
	whitelistPathLimit   = 1024
	whitelistRegexBudget = 8192
)

// Keep literal "\\" intact via leftmost-longest match before "\b"/"\B" so escaped backslashes (e.g. `\\b`) are preserved.
var whitelistRegexEscapes = strings.NewReplacer(`\\`, `\\`, `\b`, `(?-u:\b)`, `\B`, `(?-u:\B)`)

// WhitelistEntryInput describes one global request whitelist rule input.
type WhitelistEntryInput = whitelistEntryInput

type whitelistEntryInput struct {
	// Exact hostname or a single left-most wildcard label.
	Domain string `json:"domain" binding:"required" maxLength:"253"`
	// One of prefix, suffix, regex, or exact.
	PathMatch string `json:"path_match" binding:"required" enums:"prefix,suffix,regex,exact"`
	// Case-sensitive URL path or regular expression. The query string is excluded.
	Path string `json:"path" binding:"required" maxLength:"1024"`
}

// WhitelistEntryView describes one request whitelist rule.
type WhitelistEntryView = cpsecurity.WAFWhitelistEntry // @name model.OpenFlareWAFWhitelistEntry

// ListWhitelistEntries returns all global request whitelist rules.
func ListWhitelistEntries(ctx context.Context) ([]WhitelistEntryView, error) {
	return listWhitelistEntries(ctx)
}

// SaveWhitelistEntry creates or replaces one global request whitelist rule.
func SaveWhitelistEntry(ctx context.Context, id uint, input WhitelistEntryInput) (*WhitelistEntryView, error) {
	return saveWhitelistEntry(ctx, id, input)
}

// DeleteWhitelistEntry removes one global request whitelist rule.
func DeleteWhitelistEntry(ctx context.Context, id uint) error {
	return deleteWhitelistEntry(ctx, id)
}

func listWhitelistEntries(ctx context.Context) ([]WhitelistEntryView, error) {
	return cpsecurity.ListWAFWhitelist(ctx)
}

func deleteWhitelistEntry(ctx context.Context, id uint) error {
	return cpsecurity.DeleteWAFWhitelistEntry(ctx, id)
}

func saveWhitelistEntry(ctx context.Context, id uint, input whitelistEntryInput) (*WhitelistEntryView, error) {
	domain, err := routeidentity.NormalizeDomain(strings.TrimSuffix(strings.TrimSpace(input.Domain), "."))
	if err != nil {
		return nil, &RuleValidationError{Err: errors.New(errWhitelistDomain)}
	}
	path := strings.TrimSpace(input.Path)
	if err := validateWhitelistPath(input.PathMatch, path); err != nil {
		return nil, &RuleValidationError{Err: err}
	}
	entry := &cpsecurity.WAFWhitelistEntry{ID: id, Domain: domain, PathMatch: input.PathMatch, Path: path}
	if err := cpsecurity.SaveWAFWhitelistEntry(ctx, entry); err != nil {
		return nil, err
	}
	return entry, nil
}

func validateWhitelistPath(mode, path string) error {
	if path == "" || len(path) > whitelistPathLimit || strings.ContainsFunc(path, unicode.IsControl) {
		return errors.New(errWhitelistPath)
	}
	switch mode {
	case whitelistRegexMatch:
		_, err := whitelistRegex(path)
		return err
	case "prefix", "exact":
		if !strings.HasPrefix(path, "/") {
			return errors.New(errWhitelistAbsolutePath)
		}
	case "suffix":
	default:
		return errors.New(errWhitelistPathMatch)
	}
	if strings.ContainsAny(path, "?#") || strings.ContainsFunc(path, unicode.IsSpace) {
		return errors.New(errWhitelistPath)
	}
	return nil
}

func whitelistRegex(path string) (string, error) {
	return compileEdgeRegex(path, whitelistRegexBudget, errors.New(errWhitelistRegex), errors.New(errWhitelistRegexComplex))
}

func compileEdgeRegex(pattern string, budget int, invalidErr, complexErr error) (string, error) {
	expr, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return "", invalidErr
	}
	program, err := syntax.Compile(expr.Simplify())
	if err != nil {
		return "", invalidErr
	}
	// Bound the expanded program before distributing it to the Edge compiler.
	remaining := budget
	for _, instruction := range program.Inst {
		remaining -= 1 + len(instruction.Rune)
		if remaining < 0 {
			return "", complexErr
		}
		for _, r := range instruction.Rune {
			if !utf8.ValidRune(r) {
				return "", invalidErr
			}
		}
	}
	// Canonical syntax expands character classes. The Edge needs no capture names
	// and must use Go's ASCII word boundary semantics.
	clearCaptureNames(expr)
	return whitelistRegexEscapes.Replace(expr.String()), nil
}

func clearCaptureNames(expr *syntax.Regexp) {
	expr.Name = ""
	for _, part := range expr.Sub {
		clearCaptureNames(part)
	}
}

// SnapshotWAFWhitelist loads the global whitelist with Edge-compatible path expressions.
func SnapshotWAFWhitelist(ctx context.Context) ([]edgeconfig.WAFWhitelistEntry, error) {
	entries, err := cpsecurity.ListWAFWhitelist(ctx)
	if err != nil {
		return nil, err
	}
	snapshot := make([]edgeconfig.WAFWhitelistEntry, 0, len(entries))
	for _, entry := range entries {
		path := entry.Path
		if entry.PathMatch == whitelistRegexMatch {
			path, err = whitelistRegex(path)
			if err != nil {
				return nil, fmt.Errorf("compile WAF whitelist entry %d: %w", entry.ID, err)
			}
		}
		snapshot = append(snapshot, edgeconfig.WAFWhitelistEntry{
			Domain: entry.Domain, PathMatch: entry.PathMatch, Path: path,
		})
	}
	return snapshot, nil
}
