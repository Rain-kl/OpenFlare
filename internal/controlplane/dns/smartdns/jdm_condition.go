// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package smartdns

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

func formatFloatExpr(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "0"
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func marshalStringSliceExpr(items []string) string {
	cleaned := make([]string, 0, len(items))
	for _, s := range items {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	raw, _ := json.Marshal(cleaned)
	return string(raw)
}

func intPtrIfPositive(v int) *int {
	if v <= 0 {
		return nil
	}
	cp := v
	return &cp
}

type condToken struct {
	kind string // ident, string, number, op, lparen, rparen, lbrack, rbrack, comma
	val  string
}

func parseConditionTokens(expr string) ([]condToken, error) {
	var tokens []condToken
	i := 0
	for i < len(expr) {
		ch := expr[i]
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			i++
			continue
		}
		tok, nextIdx, err := nextConditionToken(expr, i)
		if err != nil {
			return nil, err
		}
		tokens = append(tokens, tok)
		i = nextIdx
	}
	return tokens, nil
}

func nextConditionToken(expr string, i int) (condToken, int, error) {
	ch := expr[i]
	if tok, ok := delimiterToken(ch); ok {
		return tok, i + 1, nil
	}
	if ch == '"' || ch == '\'' {
		return scanQuotedConditionToken(expr, i, ch)
	}
	if tok, nextIdx, handled, err := scanOperatorToken(expr, i, ch); handled || err != nil {
		return tok, nextIdx, err
	}
	if ch >= '0' && ch <= '9' {
		end := i
		for end < len(expr) && expr[end] >= '0' && expr[end] <= '9' {
			end++
		}
		return condToken{kind: tokKindNumber, val: expr[i:end]}, end, nil
	}
	if isIdentStart(ch) {
		return scanWordConditionToken(expr, i), scanWordEnd(expr, i), nil
	}
	return condToken{}, i, fmt.Errorf("unexpected character %q", ch)
}

func delimiterToken(ch byte) (condToken, bool) {
	switch ch {
	case '(':
		return condToken{kind: tokKindLParen, val: "("}, true
	case ')':
		return condToken{kind: tokKindRParen, val: ")"}, true
	case '[':
		return condToken{kind: tokKindLBrack, val: "["}, true
	case ']':
		return condToken{kind: tokKindRBrack, val: "]"}, true
	case ',':
		return condToken{kind: tokKindComma, val: ","}, true
	default:
		return condToken{}, false
	}
}

func scanOperatorToken(expr string, i int, ch byte) (condToken, int, bool, error) {
	nextCh := byte(0)
	if i+1 < len(expr) {
		nextCh = expr[i+1]
	}
	switch ch {
	case '&':
		if nextCh == '&' {
			return condToken{kind: tokKindOp, val: "&&"}, i + twoCharOpLen, true, nil
		}
		return condToken{}, i, true, fmt.Errorf("unexpected char '&'")
	case '|':
		if nextCh == '|' {
			return condToken{kind: tokKindOp, val: "||"}, i + twoCharOpLen, true, nil
		}
		return condToken{}, i, true, fmt.Errorf("unexpected char '|'")
	case '=':
		if nextCh == '=' {
			return condToken{kind: tokKindOp, val: "=="}, i + twoCharOpLen, true, nil
		}
		return condToken{}, i, true, fmt.Errorf("unexpected char '='")
	case '!':
		if nextCh == '=' {
			return condToken{kind: tokKindOp, val: "!="}, i + twoCharOpLen, true, nil
		}
		return condToken{kind: tokKindOp, val: "!"}, i + 1, true, nil
	case '>':
		if nextCh == '=' {
			return condToken{kind: tokKindOp, val: ">="}, i + twoCharOpLen, true, nil
		}
		return condToken{}, i, true, fmt.Errorf("expected '>='")
	case '<':
		return condToken{kind: tokKindOp, val: "<"}, i + 1, true, nil
	default:
		return condToken{}, i, false, nil
	}
}

func scanQuotedConditionToken(expr string, i int, quote byte) (condToken, int, error) {
	pos := i + 1
	start := pos
	for pos < len(expr) && expr[pos] != quote {
		if expr[pos] == '\\' && pos+1 < len(expr) {
			pos++
		}
		pos++
	}
	if pos >= len(expr) {
		return condToken{}, pos, fmt.Errorf("unterminated string")
	}
	return condToken{kind: tokKindString, val: expr[start:pos]}, pos + 1, nil
}

func scanWordEnd(expr string, i int) int {
	pos := i
	for pos < len(expr) && isIdentPart(expr[pos]) {
		pos++
	}
	return pos
}

func scanWordConditionToken(expr string, i int) condToken {
	word := expr[i:scanWordEnd(expr, i)]
	switch word {
	case "and":
		return condToken{kind: tokKindOp, val: "&&"}
	case "or":
		return condToken{kind: tokKindOp, val: "||"}
	case "not":
		return condToken{kind: tokKindOp, val: "!"}
	case opIn, opContains:
		return condToken{kind: tokKindOp, val: word}
	default:
		return condToken{kind: tokKindIdent, val: word}
	}
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9') || c == '.'
}
