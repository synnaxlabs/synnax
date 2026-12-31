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
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	// maxLength is the longest handle that the schema accepts.
	maxLength = 63
	// maxCasedLength is the longest handle of a type that keeps capitals.
	maxCasedLength = 128
	// folder is the file that holds the name of a folder.
	folder = "folder"
)

// reserved reports whether no file of a record can have the name h.
func reserved(h Handle) bool {
	return strings.EqualFold(h, folder) || filename.IsReserved(h)
}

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

// Check returns an error wrapping validate.ErrValidation when h cannot name a file: the
// word folder, or a device name of Windows such as com1, in any case. The schema checks
// the characters and the length of a handle.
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

// From returns the handle of a record with the given name, such as daq_read for
// "DAQ Read". It drops accents and turns each stretch of other characters into one
// underscore. It puts an underscore before a first digit and before a word that Check
// refuses. It returns fallback when the name holds no letter or digit of a handle.
func From(name string, fallback Handle) Handle {
	return from(cases.Fold().String(norm.NFKD.String(name)), fallback, maxLength)
}

// FromCased returns the handle of a record whose type keeps capitals, such as DAQ_Read
// for "DAQ Read". It returns a name that is a handle as it is, unless Check refuses it,
// and makes any other as From does.
func FromCased(name string, fallback Handle) Handle {
	if FitsCased(name) && !reserved(name) {
		return name
	}
	return from(norm.NFKD.String(name), fallback, maxCasedLength)
}

// FitsCased reports whether the schema of a type that keeps capitals accepts name as a
// handle.
func FitsCased(name string) bool {
	return len(name) <= maxCasedLength && validate.IsIdentifier(name)
}

// from makes a handle of at most length bytes from the letters and digits of text.
func from(text string, fallback Handle, length int) Handle {
	var b strings.Builder
	b.Grow(len(text))
	gap := false
	for _, r := range text {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			gap = true
			continue
		}
		if b.Len() == 0 {
			if r <= '9' {
				b.WriteByte('_')
			}
		} else if gap {
			b.WriteByte('_')
		}
		gap = false
		b.WriteRune(r)
	}
	if b.Len() == 0 {
		return fallback
	}
	made := cut(b.String(), length)
	if reserved(made) {
		return "_" + made
	}
	return made
}

// Numbered returns base with the number n after it, such as daq_read_2. It cuts base
// where the result would be too long for a handle.
func Numbered(base Handle, n int) Handle { return numbered(base, n, maxLength) }

// NumberedCased returns what Numbered does for a type that keeps capitals.
func NumberedCased(base Handle, n int) Handle {
	return numbered(base, n, maxCasedLength)
}

func numbered(base Handle, n, length int) Handle {
	suffix := "_" + strconv.Itoa(n)
	return cut(base, length-len(suffix)) + suffix
}

// cut returns s with at most length bytes and no underscore where it cuts.
func cut(s string, length int) string {
	if len(s) <= length {
		return s
	}
	return strings.TrimRight(s[:length], "_")
}
