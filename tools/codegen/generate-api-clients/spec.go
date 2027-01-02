// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
)

const (
	responseAnySuffix = "internal_shared_response.Any"
	refPrefix         = "#/definitions/"
)

type swaggerDoc struct {
	Paths       map[string]map[string]swaggerOp `json:"paths"`
	Definitions map[string]*swaggerSchema       `json:"definitions"`
}

type swaggerOp struct {
	OperationID string                      `json:"operationId"`
	Tags        []string                    `json:"tags"`
	Summary     string                      `json:"summary"`
	Description string                      `json:"description"`
	Parameters  []swaggerParam              `json:"parameters"`
	Responses   map[string]swaggerRespEntry `json:"responses"`
}

type swaggerParam struct {
	Name        string         `json:"name"`
	In          string         `json:"in"`
	Description string         `json:"description"`
	Required    bool           `json:"required"`
	Type        string         `json:"type"`
	Format      string         `json:"format"`
	Enum        []any          `json:"enum"`
	Items       *swaggerSchema `json:"items"`
	Schema      *swaggerSchema `json:"schema"`
}

type swaggerRespEntry struct {
	Description string         `json:"description"`
	Schema      *swaggerSchema `json:"schema"`
}

type swaggerSchema struct {
	Ref                  string                    `json:"$ref"`
	Type                 string                    `json:"type"`
	Format               string                    `json:"format"`
	Description          string                    `json:"description"`
	Properties           map[string]*swaggerSchema `json:"properties"`
	Required             []string                  `json:"required"`
	Items                *swaggerSchema            `json:"items"`
	AdditionalProperties any                       `json:"additionalProperties"`
	AllOf                []*swaggerSchema          `json:"allOf"`
	Enum                 []any                     `json:"enum"`
}

type collectedOp struct {
	ID          string
	Method      string
	Path        string
	Summary     string
	Description string
	RawResponse bool
	PathParams  []swaggerParam
	QueryParams []swaggerParam
	Headers     []swaggerParam
	BodyParam   *swaggerParam
	Response    *swaggerSchema // Unwrapped data schema from response.Any envelope, nil if none/raw.
}

var allowedHTTPMethods = map[string]bool{
	"get":    true,
	"post":   true,
	"put":    true,
	"patch":  true,
	"delete": true,
}

func collectOperations(spec swaggerDoc, tag string, excludePaths, rawPaths []string) ([]collectedOp, error) {
	excluded := toSet(excludePaths)
	rawSet := toSet(rawPaths)
	ops := make([]collectedOp, 0)
	seenIDs := make(map[string]string)

	for path, methods := range spec.Paths {
		if excluded[path] {
			continue
		}
		for method, op := range methods {
			lower := strings.ToLower(method)
			if !allowedHTTPMethods[lower] {
				continue
			}
			if !slices.Contains(op.Tags, tag) {
				continue
			}
			if strings.TrimSpace(op.OperationID) == "" {
				return nil, fmt.Errorf("%s %s (tag=%s) is missing operationId (@ID)", strings.ToUpper(lower), path, tag)
			}
			if prev, dup := seenIDs[op.OperationID]; dup {
				return nil, fmt.Errorf("duplicate operationId %q on %s %s and %s", op.OperationID, strings.ToUpper(lower), path, prev)
			}
			seenIDs[op.OperationID] = strings.ToUpper(lower) + " " + path

			item := collectedOp{
				ID:          op.OperationID,
				Method:      strings.ToUpper(lower),
				Path:        path,
				Summary:     strings.TrimSpace(op.Summary),
				Description: strings.TrimSpace(op.Description),
				RawResponse: rawSet[path],
			}
			for _, p := range op.Parameters {
				pCopy := p
				switch p.In {
				case "path":
					item.PathParams = append(item.PathParams, pCopy)
				case "query":
					item.QueryParams = append(item.QueryParams, pCopy)
				case "header":
					item.Headers = append(item.Headers, pCopy)
				case "body":
					item.BodyParam = &pCopy
				}
			}
			item.Response = unwrapEnvelopeSchema(op.Responses["200"].Schema)
			if item.Response != nil && item.Response.Type == "file" {
				item.RawResponse = true
			}
			ops = append(ops, item)
		}
	}

	if len(ops) == 0 {
		return nil, fmt.Errorf("no operations found for tag %q", tag)
	}
	slices.SortFunc(ops, func(a, b collectedOp) int {
		if c := strings.Compare(a.ID, b.ID); c != 0 {
			return c
		}
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return strings.Compare(a.Method, b.Method)
	})
	return ops, nil
}

// unwrapEnvelopeSchema extracts the inner `data` schema from OpenFlare's
// `allOf: [{ $ref: "...response.Any" }, { properties: { data: T } }]` pattern.
func unwrapEnvelopeSchema(schema *swaggerSchema) *swaggerSchema {
	if schema == nil {
		return nil
	}
	if len(schema.AllOf) > 0 {
		var isEnvelope bool
		var data *swaggerSchema
		for _, part := range schema.AllOf {
			if strings.HasSuffix(part.Ref, responseAnySuffix) {
				isEnvelope = true
			}
			if d, ok := part.Properties["data"]; ok {
				data = d
			}
		}
		if isEnvelope {
			return data
		}
	}
	if strings.HasSuffix(schema.Ref, responseAnySuffix) {
		return nil
	}
	return schema
}

func refDefName(ref string) (string, bool) {
	if !strings.HasPrefix(ref, refPrefix) {
		return "", false
	}
	return strings.TrimPrefix(ref, refPrefix), true
}

func collectDefinitions(spec swaggerDoc, ops []collectedOp) ([]string, map[string]string, error) {
	visited := make(map[string]bool)
	var visit func(s *swaggerSchema) error
	visit = func(s *swaggerSchema) error {
		if s == nil {
			return nil
		}
		if s.Ref != "" {
			name, ok := refDefName(s.Ref)
			if !ok {
				return fmt.Errorf("unsupported $ref format: %s", s.Ref)
			}
			if visited[name] {
				return nil
			}
			def, exists := spec.Definitions[name]
			if !exists {
				return fmt.Errorf("unresolved $ref: %s", s.Ref)
			}
			visited[name] = true
			return visit(def)
		}
		for _, part := range s.AllOf {
			if err := visit(part); err != nil {
				return err
			}
		}
		if err := visit(s.Items); err != nil {
			return err
		}
		propKeys := sortedKeys(s.Properties)
		for _, k := range propKeys {
			if err := visit(s.Properties[k]); err != nil {
				return err
			}
		}
		if ap, ok := s.AdditionalProperties.(map[string]any); ok {
			if ref, ok := ap["$ref"].(string); ok {
				if err := visit(&swaggerSchema{Ref: ref}); err != nil {
					return err
				}
			}
		}
		return nil
	}

	for _, op := range ops {
		if op.BodyParam != nil {
			if err := visit(op.BodyParam.Schema); err != nil {
				return nil, nil, err
			}
		}
		if !op.RawResponse {
			if err := visit(op.Response); err != nil {
				return nil, nil, err
			}
		}
	}

	defNames := make([]string, 0, len(visited))
	for name := range visited {
		defNames = append(defNames, name)
	}
	slices.Sort(defNames)

	shortNames := allocateShortNames(defNames)
	return defNames, shortNames, nil
}

// allocateShortNames strips Go package/module prefixes while deterministically
// resolving collisions when two definitions share the same trailing type name.
func allocateShortNames(defNames []string) map[string]string {
	candidates := make(map[string][]string)
	for _, full := range defNames {
		base := shortBaseName(full)
		candidates[base] = append(candidates[base], full)
	}
	result := make(map[string]string, len(defNames))
	used := make(map[string]bool, len(defNames))
	for _, full := range defNames {
		base := shortBaseName(full)
		name := base
		if len(candidates[base]) > 1 {
			name = qualifiedShortName(full)
		}
		unique := name
		for i := 2; used[unique]; i++ {
			unique = fmt.Sprintf("%s%d", name, i)
		}
		used[unique] = true
		result[full] = unique
	}
	return result
}

func shortBaseName(full string) string {
	idx := strings.LastIndex(full, ".")
	if idx >= 0 && idx+1 < len(full) {
		return toPascalCase(full[idx+1:])
	}
	return toPascalCase(full)
}

func qualifiedShortName(full string) string {
	idx := strings.LastIndex(full, ".")
	if idx < 0 {
		return toPascalCase(full)
	}
	pkgPart := full[:idx]
	typePart := full[idx+1:]
	parts := strings.Split(pkgPart, "_")
	lastPkg := parts[len(parts)-1]
	return toPascalCase(lastPkg) + toPascalCase(typePart)
}

func additionalPropsSchema(raw any) *swaggerSchema {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	out := &swaggerSchema{}
	if ref, ok := m["$ref"].(string); ok {
		out.Ref = ref
	}
	if typ, ok := m["type"].(string); ok {
		out.Type = typ
	}
	if format, ok := m["format"].(string); ok {
		out.Format = format
	}
	if items, ok := m["items"].(map[string]any); ok {
		child := &swaggerSchema{}
		if ref, ok := items["$ref"].(string); ok {
			child.Ref = ref
		}
		if typ, ok := items["type"].(string); ok {
			child.Type = typ
		}
		out.Items = child
	}
	return out
}

func toSet(items []string) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, item := range items {
		out[item] = true
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func splitIdentWords(s string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, string(cur))
			cur = cur[:0]
		}
	}
	runes := []rune(s)
	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if len(cur) > 0 && unicode.IsUpper(r) {
			prev := runes[i-1]
			var next rune
			if i+1 < len(runes) {
				next = runes[i+1]
			}
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (next != 0 && unicode.IsLower(next)) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return words
}

func toPascalCase(s string) string {
	words := splitIdentWords(s)
	var b strings.Builder
	for _, w := range words {
		if w == "" {
			continue
		}
		lower := strings.ToLower(w)
		b.WriteString(strings.ToUpper(lower[:1]))
		b.WriteString(lower[1:])
	}
	return b.String()
}

func toCamelCase(s string) string {
	p := toPascalCase(s)
	if p == "" {
		return ""
	}
	return strings.ToLower(p[:1]) + p[1:]
}

func toSnakeCase(s string) string {
	words := splitIdentWords(s)
	for i, w := range words {
		words[i] = strings.ToLower(w)
	}
	return strings.Join(words, "_")
}

func toUpperSnakeCase(s string) string {
	return strings.ToUpper(toSnakeCase(s))
}

func stripOperationPrefix(opID, prefix string) string {
	if prefix == "" {
		return opID
	}
	idSnake := toSnakeCase(opID)
	prefixSnake := toSnakeCase(prefix)
	if strings.HasPrefix(idSnake, prefixSnake+"_") {
		return strings.TrimPrefix(idSnake, prefixSnake+"_")
	}
	return opID
}

func isRequired(schema *swaggerSchema, field string) bool {
	return schema != nil && slices.Contains(schema.Required, field)
}

func sanitizeDocLine(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
}
