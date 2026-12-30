// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// needsRename reports whether the upgrade renames s, because a path cannot hold it: an
// empty name, a name with a '.', or a name with invalid UTF-8. Other stored names stay
// as they are.
func needsRename(s string) bool {
	return s == "" || strings.ContainsRune(s, '.') || !utf8.ValidString(s)
}

// normalizeName returns s in Unicode Normalization Form C.
func normalizeName(s string) string { return norm.NFC.String(s) }

// sanitizeName returns s rewritten so that needsRename reports false for it: each
// invalid byte becomes U+FFFD and each '.' becomes '_', in NFC. It returns "" when s is
// empty.
func sanitizeName(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	// A range decodes each invalid byte as its own utf8.RuneError.
	for _, r := range s {
		if r == '.' {
			r = '_'
		}
		b.WriteRune(r)
	}
	return normalizeName(b.String())
}

// hasOuterSpace reports whether s starts or ends with whitespace, which the name of a
// channel cannot.
func hasOuterSpace(s string) bool { return strings.TrimSpace(s) != s }

// sanitizeChannelName returns s as sanitizeName does, with no whitespace at its ends.
// It
// returns "" when nothing is left.
func sanitizeChannelName(s string) string { return strings.TrimSpace(sanitizeName(s)) }

// inNFC reports whether s is in Unicode Normalization Form C.
func inNFC(s string) bool { return norm.NFC.IsNormalString(s) }
