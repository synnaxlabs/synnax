// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package stringer

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Sentence returns s, such as the message of an error, with an upper case first letter
// and a period at its end. A question or exclamation mark at the end gets no period. A
// name, a path, or an address at the start, such as key_or_name or can0, keeps its
// case. It returns empty text as it is.
func Sentence(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	start := s[:n]
	if !startsWithName(s) {
		start = string(unicode.ToUpper(r))
	}
	text := start + s[n:]
	if strings.HasSuffix(text, ".") || strings.HasSuffix(text, "?") ||
		strings.HasSuffix(text, "!") {
		return text
	}
	return text + "."
}

// Sentences returns s, such as the message of joined errors, with a Sentence on each of
// its lines.
func Sentences(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = Sentence(line)
	}
	return strings.Join(lines, "\n")
}

// startsWithName reports whether the first word of s is a name and not a plain word: it
// holds a digit, a capital after its first letter, or a mark that joins words.
func startsWithName(s string) bool {
	word, _, _ := strings.Cut(s, " ")
	word, _, _ = strings.Cut(word, "\n")
	word = strings.TrimRight(word, ".,:;!?")
	return strings.IndexFunc(word, func(r rune) bool {
		return unicode.IsDigit(r) || strings.ContainsRune("_./:@", r)
	}) >= 0 || strings.IndexFunc(word, unicode.IsUpper) > 0
}
