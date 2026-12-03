// ShallowCEL is the default CELCompiler: a structural check that
// rejects malformed expressions without a CEL parser dependency. It is
// deliberately shallow — it proves nothing about types or semantics;
// production wiring can substitute the real parser behind the same
// one-method seam.
package workflows

import (
	"errors"
	"strings"
)

// ShallowCEL implements CELCompiler.
type ShallowCEL struct{}

// Compile reports whether expr is structurally plausible CEL: balanced
// quotes, brackets, and parentheses over the expression alphabet.
func (ShallowCEL) Compile(expr string) error {
	e := strings.TrimSpace(expr)
	if e == "" {
		return errors.New("empty expression")
	}
	if len(e) > 4096 {
		return errors.New("expression too long")
	}
	var depthParen, depthBracket int
	inQuote := byte(0)
	for i := 0; i < len(e); i++ {
		c := e[i]
		if inQuote != 0 {
			switch c {
			case inQuote:
				inQuote = 0
			case '\n', '\r':
				return errors.New("newline inside string literal")
			case '\\':
				if i+1 >= len(e) {
					return errors.New("dangling escape")
				}
				i++
			}
			continue
		}
		switch c {
		case '\'', '"':
			inQuote = c
		case '(':
			depthParen++
		case ')':
			depthParen--
			if depthParen < 0 {
				return errors.New("unbalanced parenthesis")
			}
		case '[':
			depthBracket++
		case ']':
			depthBracket--
			if depthBracket < 0 {
				return errors.New("unbalanced bracket")
			}
		default:
			if !celByte(c) {
				return errors.New("character not in the CEL alphabet: " + string(c))
			}
		}
	}
	if inQuote != 0 {
		return errors.New("unterminated string literal")
	}
	if depthParen != 0 {
		return errors.New("unbalanced parenthesis")
	}
	if depthBracket != 0 {
		return errors.New("unbalanced bracket")
	}
	switch e[len(e)-1] {
	case '&', '|', '=', '<', '>', '!', '+', '-', '*', '/', '%', '?', ':', ',', '.':
		return errors.New("expression ends with an operator")
	}
	return nil
}

// celByte is the byte set structural CEL may contain: identifiers,
// numbers, string delimiters, operators, and container punctuation.
func celByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	switch c {
	case '_', '.', ',', '[', ']', '(', ')', '{', '}', '"', '\'',
		'+', '-', '*', '/', '%', '<', '>', '=', '!', '&', '|', '?', ':', '@', ' ':
		return true
	}
	return c == '\t'
}
