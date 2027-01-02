// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/text/unicode/norm"
)

// PathSeparator joins the segments of a path. A path segment never holds it.
const PathSeparator = '.'

// isPathSegment reports whether s can name one segment of a path: valid UTF-8, not
// empty after trimming spaces, and with no '.' and no character that shows as nothing
// or as a space other than U+0020.
func isPathSegment(s string) bool {
	if ascii, ok := asciiPathSegment(s); ascii {
		return ok
	}
	if !utf8.ValidString(s) || strings.Trim(s, " ") == "" {
		return false
	}
	for _, r := range s {
		if r == PathSeparator || isInvisible(r) {
			return false
		}
	}
	return true
}

// checkSegment returns a validation error when a path cannot hold name, the name of a
// channel or a folder. It leaves an empty name to its caller.
func checkSegment(name string) error {
	if name == "" || isPathSegment(name) {
		return nil
	}
	return validate.Errorf(
		"'%s' must hold a visible character, and no '.' or invisible character", name,
	)
}

// checkName returns a validation error when a channel cannot take name: a path cannot
// hold it, or it starts or ends with a space. It leaves an empty name to its caller.
func checkName(name string) error {
	if err := checkSegment(name); err != nil {
		return err
	}
	// checkSegment refuses every other whitespace character.
	if strings.HasPrefix(name, " ") || strings.HasSuffix(name, " ") {
		return validate.Errorf("'%s' must not start or end with a space", name)
	}
	return nil
}

// reservedPath is the path that a write gives the time of its channels under.
const reservedPath = "time"

// checkPath returns a validation error when a channel cannot take name in the folder g,
// or at the top level when g is nil. A stored channel keeps a path that it refuses.
func checkPath(g *group.Key, name string) error {
	if g != nil || name != reservedPath {
		return nil
	}
	return validate.Errorf(
		"'%s' is the time of the samples in a write, so no channel can have that path",
		reservedPath,
	)
}

// asciiPathSegment reports whether s is all ASCII, and if so whether it passes the rule
// of isPathSegment. It reports true for a refused byte before it sees the rest of s,
// since s then fails either way.
func asciiPathSegment(s string) (ascii, ok bool) {
	visible := false
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= utf8.RuneSelf:
			return false, false
		case c == PathSeparator || c < ' ' || c == 0x7f:
			return true, false
		case c != ' ':
			visible = true
		}
	}
	return true, visible
}

// brailleBlank is U+2800, a symbol (So) that shows as nothing.
const brailleBlank = '\u2800'

// isInvisible reports whether r shows as nothing or as a space other than U+0020: the
// categories Cc, Cf, Zl, Zp, and Zs, the default ignorable code points, and U+2800.
func isInvisible(r rune) bool {
	if r == ' ' {
		return false
	}
	if r == brailleBlank {
		return true
	}
	return unicode.In(r, invisibleTables...)
}

// invisibleTables are the tables of the characters that isInvisible refuses.
var invisibleTables = []*unicode.RangeTable{
	unicode.Cc,
	unicode.Cf,
	unicode.Zl,
	unicode.Zp,
	unicode.Zs,
	unicode.Other_Default_Ignorable_Code_Point,
	unicode.Variation_Selector,
}

// normalizeName returns s in Unicode Normalization Form C, the one form in which names
// are stored and compared.
func normalizeName(s string) string { return norm.NFC.String(s) }
