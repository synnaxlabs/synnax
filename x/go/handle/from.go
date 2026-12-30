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
	// folder is the file that holds the name of a folder.
	folder = "folder"
)

// reserved reports whether no file of a record can have the name h.
func reserved(h Handle) bool { return h == folder || filename.IsReserved(h) }

// Check returns an error wrapping validate.ErrValidation when h cannot name a file: the
// word folder, or a device name of Windows such as com1. The schema checks the
// characters and the length of a handle.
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
	made := cut(b.String(), maxLength)
	if reserved(made) {
		return "_" + made
	}
	return made
}

// Numbered returns base with the number n after it, such as daq_read_2. It cuts base
// where the result would be too long for a handle.
func Numbered(base Handle, n int) Handle {
	suffix := "_" + strconv.Itoa(n)
	return cut(base, maxLength-len(suffix)) + suffix
}

// cut returns s with at most length bytes and no underscore where it cuts.
func cut(s string, length int) string {
	if len(s) <= length {
		return s
	}
	return strings.TrimRight(s[:length], "_")
}
