package filter

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokString
	tokParenOpen
	tokParenClose
	tokComma
	tokOp
)

type token struct {
	kind tokenKind
	text string
	op   Op
	pos  int
}

// lex turns input into tokens in one pass. A slice rather than a
// channel: a query is never long enough to need streaming.
func lex(input string) ([]token, error) {
	var toks []token
	pos := 0

	emit := func(kind tokenKind, text string, op Op, at int) {
		toks = append(toks, token{kind: kind, text: text, op: op, pos: at})
	}

	for pos < len(input) {
		r, width := utf8.DecodeRuneInString(input[pos:])

		switch {
		case unicode.IsSpace(r):
			pos += width
		case r == '(':
			emit(tokParenOpen, "(", 0, pos)
			pos += width
		case r == ')':
			emit(tokParenClose, ")", 0, pos)
			pos += width
		case r == ',':
			emit(tokComma, ",", 0, pos)
			pos += width
		case r == '"':
			quoted, n, ok := lexQuoted(input[pos+1:])
			if !ok {
				return nil, fmt.Errorf("%w: unclosed quote at %d", ErrInvalid, pos)
			}

			emit(tokString, quoted, 0, pos)
			pos += n + 1
		case r == '=' || r == '!' || r == '<' || r == '>':
			op, n, err := lexOperator(input[pos:])
			if err != nil {
				return nil, fmt.Errorf("%w: %w at %d", ErrInvalid, err, pos)
			}

			emit(tokOp, input[pos:pos+n], op, pos)
			pos += n
		default:
			start := pos
			for pos < len(input) {
				r, width := utf8.DecodeRuneInString(input[pos:])
				if unicode.IsSpace(r) || strings.ContainsRune(`(),="!<>`, r) {
					break
				}

				pos += width
			}

			word := input[start:pos]
			switch strings.ToUpper(word) {
			case "AND":
				emit(tokOp, word, OpAnd, start)
			case "OR":
				emit(tokOp, word, OpOr, start)
			case "NOT":
				emit(tokOp, word, OpNot, start)
			case "CONTAINS":
				emit(tokOp, word, OpContains, start)
			case "IN":
				emit(tokOp, word, OpIn, start)
			case "EXISTS":
				emit(tokOp, word, OpExists, start)
			default:
				emit(tokString, word, 0, start)
			}
		}
	}

	emit(tokEOF, "", 0, pos)

	return toks, nil
}

// lexOperator reads the one or two character operator at the head of s.
func lexOperator(s string) (Op, int, error) {
	two := ""
	if len(s) >= 2 {
		two = s[:2]
	}

	switch two {
	case "=~":
		return OpRe, 2, nil
	case "!~":
		return OpNotRe, 2, nil
	case "!=":
		return OpNotEq, 2, nil
	case ">=":
		return OpGtEq, 2, nil
	case "<=":
		return OpLtEq, 2, nil
	}

	switch s[0] {
	case '=':
		return OpEq, 1, nil
	case '>':
		return OpGt, 1, nil
	case '<':
		return OpLt, 1, nil
	}

	return 0, 0, fmt.Errorf("invalid operator %q", s[:1])
}

// lexQuoted reads a quoted value from just past its opening quote, and
// how many bytes it took with the closing one.
//
// A backslash escapes a quote and nothing else, and stays as it is before
// anything else, itself included: most quoted values are regular
// expressions, where a backslash already means something. So a quote
// behind an odd run of them is part of the value.
func lexQuoted(s string) (value string, n int, ok bool) {
	var out []byte

	escaped := false

	for i := range len(s) {
		c := s[i]

		if c == '"' {
			if !escaped {
				return string(out), i + 1, true
			}

			// Over the backslash that escaped it.
			out[len(out)-1] = c
			escaped = false

			continue
		}

		out = append(out, c)
		escaped = c == '\\' && !escaped
	}

	return "", 0, false
}
