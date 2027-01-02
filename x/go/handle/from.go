// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package handle makes the handle of a record, the short text that files, links, and
// scripts name it by, from its name.
package handle

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/filename"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	// maxMade is the longest handle that From makes.
	maxMade = 63
	// maxTyped is the longest handle that a person can type, which the schema of a
	// channel and of an Arc allows.
	maxTyped = 128
	// folder is the file that holds the name of a folder.
	folder = "folder"
)

// keywords holds the words that Python or Arc reads as code. Case counts, as in both:
// If is a handle, and if is not.
var keywords = set.New[Handle](
	// Python
	"False", "None", "True", "and", "as", "assert", "async", "await", "break", "class",
	"continue", "def", "del", "elif", "else", "except", "finally", "for", "from",
	"global", "if", "import", "in", "is", "lambda", "nonlocal", "not", "or", "pass",
	"raise", "return", "try", "while", "with", "yield",
	// Arc
	"authority", "bool", "chan", "export", "f32", "f64", "false", "func", "i16", "i32",
	"i64", "i8", "next", "sequence", "series", "stage", "str", "struct", "true", "u16",
	"u32", "u64", "u8",
)

// reserved reports whether h is a keyword, or no file of a record can have the name h.
func reserved(h Handle) bool {
	return keywords.Contains(h) || strings.EqualFold(h, folder) ||
		filename.IsReserved(h)
}

// Fits reports whether name can be the handle of a channel or an Arc as it is: an
// identifier with at most 128 characters. Check still refuses some of them.
func Fits(name string) bool {
	return len(name) <= maxTyped && validate.IsIdentifier(name)
}

// Fold returns the form of h in which two handles that differ only in case are equal. A
// handle is unique at its place in this form, and a path finds a record by it.
func Fold(h Handle) Handle { return strings.ToLower(h) }

// CheckChange returns an error wrapping validate.ErrValidation when a record with the
// handle prev cannot take the handle next: next is empty, or Check refuses it. A handle
// that does not change passes, since an upgrade can leave one that Check refuses.
func CheckChange(prev, next Handle) error {
	if next == prev {
		return nil
	}
	if next == "" {
		return errors.Wrap(
			validate.ErrValidation, "a handle can change, but it cannot be empty",
		)
	}
	return Check(next)
}

// Check returns an error wrapping validate.ErrValidation when h is a keyword of Python
// or Arc, or cannot name a file: the word folder, or a device name of Windows such as
// com1, in any case. The schema checks the characters and the length of a handle.
func Check(h Handle) error {
	if reserved(h) {
		return errors.Wrapf(
			validate.ErrValidation,
			`"%s" is a reserved word. Use another handle, such as "_%s"`,
			h,
			h,
		)
	}
	return nil
}

// From returns the handle that the Core makes of a name, such as daq_read for
// "DAQ Read". It is lowercase, although a person can type capitals. From drops accents
// and turns each stretch of other characters into one underscore. It puts an underscore
// before a first digit and before a word that Check refuses. It returns fallback when
// the name holds no letter or digit of a handle.
func From(name string, fallback Handle) Handle {
	var b strings.Builder
	b.Grow(len(name))
	gap := false
	for _, r := range cases.Fold().String(norm.NFKD.String(name)) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			gap = true
			continue
		}
		if b.Len() == 0 && r <= '9' || b.Len() > 0 && gap {
			b.WriteByte('_')
		}
		gap = false
		b.WriteRune(r)
	}
	made := fallback
	if b.Len() > 0 {
		made = cut(b.String(), maxMade)
	}
	if reserved(made) {
		return "_" + made
	}
	return made
}

// Numbered returns base with the number n after it, such as daq_read_2. It cuts base as
// WithSuffix does.
func Numbered(base Handle, n int) Handle { return WithSuffix(base, strconv.Itoa(n)) }

// WithSuffix returns base with an underscore and suffix after it, such as
// daq_read_extra. It cuts base where the result would be longer than both base and the
// longest handle that From makes, so a handle that fits its schema still does.
func WithSuffix(base Handle, suffix string) Handle {
	suffix = "_" + suffix
	return cut(base, max(maxMade, len(base))-len(suffix)) + suffix
}

// cut returns s with at most length bytes and no underscore where it cuts.
func cut(s string, length int) string {
	if len(s) <= length {
		return s
	}
	return strings.TrimRight(s[:length], "_")
}
