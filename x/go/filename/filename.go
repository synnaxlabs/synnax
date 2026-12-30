// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package filename turns user-supplied names into filenames that are safe on every
// platform and compares filenames the way a filesystem does.
package filename

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	// maxLength is the longest single path element ext4, APFS, and NTFS accept. It
	// counts bytes, which bounds NTFS's UTF-16 limit too: a rune never takes more
	// UTF-16 code units than it takes UTF-8 bytes.
	maxLength = 255
	// placeholder names a file whose name sanitizes to nothing.
	placeholder = "_"
)

var (
	// unsafeChars matches the path separators, the characters Windows reserves, and the
	// control characters Windows forbids.
	unsafeChars = regexp.MustCompile(`[/\\<>:"|?*\x00-\x1f]`)
	// reservedNames matches the device names Windows refuses to open a file under, bare
	// or carrying an extension. Windows reads the superscript digits as digits too.
	reservedNames = regexp.MustCompile(
		`(?i)^(con|prn|aux|nul|(com|lpt)[1-9¹²³])(\.|$)`,
	)
)

// Sanitize turns a user-supplied name into a filename that writes to disk on any
// platform, carrying extension. It replaces every character a filename cannot hold
// with an underscore, drops trailing dots and spaces, prefixes an underscore to a
// Windows device name or a name starting with a dot, and shortens the name until it
// and extension together fit the longest path element a filesystem takes. Pass an
// empty extension for a name that carries none.
//
// A name that sanitizes to nothing, such as one holding dots and spaces alone, comes
// back as a single underscore.
//
// It returns a validation error for an extension that fills a filename by itself,
// which no name can rescue.
//
// The result is a single path element, but it is not unique: two names can sanitize to
// one, and shortening makes that more likely. Callers that need distinct files must
// compare the results with Fold.
func Sanitize(name, extension string) (string, error) {
	budget := maxLength - len(extension)
	if budget <= 0 {
		return "", errors.Wrapf(
			validate.ErrValidation,
			"extension %q leaves no room for a filename",
			extension,
		)
	}
	name = fit(unsafeChars.ReplaceAllString(name, "_"), budget)
	// A leading dot hides the file on Unix-like systems, so it gets a prefix too.
	if IsReserved(name) || strings.HasPrefix(name, ".") {
		// Hold a byte back for the prefix so the whole name still fits.
		name = "_" + fit(name, budget-1)
	}
	if name == "" {
		name = placeholder
	}
	return name + extension, nil
}

// IsReserved reports whether name is a device name that Windows refuses to open a file
// under, such as con or com1, in any case, bare or carrying an extension.
func IsReserved(name string) bool { return reservedNames.MatchString(name) }

// WithSuffix inserts suffix between name's base and extension, shortening the base
// until the result fits the longest path element a filesystem takes. name must carry
// extension, as Sanitize returns it; pass an empty extension for a name without one.
func WithSuffix(name, suffix, extension string) string {
	base := strings.TrimSuffix(name, extension)
	base = fit(base, maxLength-len(suffix)-len(extension))
	return base + suffix + extension
}

// fit shortens name to maxBytes bytes, cutting on a rune boundary, and drops the
// trailing dots and spaces Windows drops. It trims after cutting because the cut can
// expose a dot or a space the original name buried.
func fit(name string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	for len(name) > maxBytes {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return strings.TrimRight(name, ". ")
}

// Stem strips name's directory segments and trailing extension. Both path separators
// are cut, so a name built on any platform resolves the same way. An empty name stays
// empty.
func Stem(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	return strings.TrimSuffix(name, filepath.Ext(name))
}

// Fold reduces name to the form two filenames must be compared in: case-folded and
// Unicode-normalized. Names differing only by case or by Unicode composition address
// the same file on macOS and Windows, so comparing the raw strings reports two files
// where the filesystem has one.
func Fold(name string) string {
	// Folding is stateful, so it cannot be shared between goroutines. It can also
	// denormalize, so the result is normalized again.
	return norm.NFC.String(cases.Fold().String(norm.NFC.String(name)))
}
