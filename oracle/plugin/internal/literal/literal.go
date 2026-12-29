// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package literal renders schema values as source literals shared by the plugins.
package literal

import (
	"fmt"
	"strconv"
	"strings"
)

// Float renders a float default as a decimal literal that reads back as v. It keeps
// the fixed six-digit form when that is exact, and falls back to the shortest exact
// form otherwise, so a small default such as 1e-7 does not become 0.000000.
func Float(v float64) string {
	fixed := strconv.FormatFloat(v, 'f', 6, 64)
	if parsed, err := strconv.ParseFloat(fixed, 64); err == nil && parsed == v {
		return fixed
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// CppString renders s as a C++ string literal. A C++ hex escape takes every hex digit
// that follows it, so the literal closes and reopens after a \x escape that a hex digit
// follows.
func CppString(s string) string {
	quoted := strconv.Quote(s)
	var b strings.Builder
	for i := 0; i < len(quoted); i++ {
		b.WriteByte(quoted[i])
		if quoted[i] != '\\' {
			continue
		}
		i++
		b.WriteByte(quoted[i])
		if quoted[i] != 'x' {
			continue
		}
		b.WriteString(quoted[i+1 : i+3])
		i += 2
		if i+1 < len(quoted) && isHexDigit(quoted[i+1]) {
			b.WriteString(`""`)
		}
	}
	return b.String()
}

func isHexDigit(c byte) bool {
	return ('0' <= c && c <= '9') || ('a' <= c && c <= 'f') || ('A' <= c && c <= 'F')
}

// TSString renders s as a double-quoted TypeScript string literal. It writes a
// character
// above U+FFFF as a surrogate pair, because JavaScript has no \U escape.
func TSString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			switch {
			case r < 0x20:
				fmt.Fprintf(&b, `\u%04X`, r)
			case r > 0xFFFF:
				v := r - 0x10000
				fmt.Fprintf(&b, `\u%04X\u%04X`, 0xD800+(v>>10), 0xDC00+(v&0x3FF))
			default:
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
