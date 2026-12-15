// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package version

import (
	"cmp"
	"strings"
)

// IsDev reports whether v is the version of a dev build: 0.0.0, or a 0.0 version that
// CI stamps with a pre-release. A dev version need not be valid semver, since its
// pre-release can hold a commit hash with a leading zero.
func IsDev(v string) bool { return strings.HasPrefix(v, "0.0.") }

// Valid reports whether v is a full semantic version without a "v" prefix or build
// metadata, such as 0.61.0 or 0.61.0-rc.1.
func Valid(v string) bool {
	p, ok := parse(v)
	return ok && !p.build
}

// Compare returns -1, 0, or +1 when a is older than, equal to, or newer than b. a and b
// are semantic versions without a "v" prefix. An invalid version is older than every
// valid one.
func Compare(a, b string) int {
	pa, okA := parse(a)
	pb, okB := parse(b)
	if !okA || !okB {
		return cmp.Compare(boolInt(okA), boolInt(okB))
	}
	for i := range pa.core {
		if c := compareNumbers(pa.core[i], pb.core[i]); c != 0 {
			return c
		}
	}
	// A version with a pre-release is older than the same version without one.
	if len(pa.pre) == 0 || len(pb.pre) == 0 {
		return cmp.Compare(len(pb.pre), len(pa.pre))
	}
	for i := range min(len(pa.pre), len(pb.pre)) {
		if c := compareIdentifiers(pa.pre[i], pb.pre[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(pa.pre), len(pb.pre))
}

type semver struct {
	core  [3]string
	pre   []string
	build bool
}

func parse(v string) (semver, bool) {
	var p semver
	v, build, hasBuild := strings.Cut(v, "+")
	if hasBuild && !validIdentifiers(build, false) {
		return p, false
	}
	p.build = hasBuild
	v, pre, hasPre := strings.Cut(v, "-")
	if hasPre {
		if !validIdentifiers(pre, true) {
			return p, false
		}
		p.pre = strings.Split(pre, ".")
	}
	parts := strings.Split(v, ".")
	if len(parts) != len(p.core) {
		return p, false
	}
	for i, part := range parts {
		if !isNumber(part) || hasLeadingZero(part) {
			return p, false
		}
		p.core[i] = part
	}
	return p, true
}

// validIdentifiers reports whether s is a dot-separated list of non-empty identifiers
// of ASCII letters, digits, and hyphens. When noLeadingZero is true, a numeric
// identifier must not have a leading zero.
func validIdentifiers(s string, noLeadingZero bool) bool {
	for id := range strings.SplitSeq(s, ".") {
		if id == "" || strings.IndexFunc(id, isNotIdentifierRune) >= 0 {
			return false
		}
		if noLeadingZero && isNumber(id) && hasLeadingZero(id) {
			return false
		}
	}
	return true
}

// compareIdentifiers orders two pre-release identifiers. Numeric identifiers compare by
// value and are older than alphanumeric ones.
func compareIdentifiers(a, b string) int {
	numA, numB := isNumber(a), isNumber(b)
	if numA && numB {
		return compareNumbers(a, b)
	}
	if numA != numB {
		return cmp.Compare(boolInt(numB), boolInt(numA))
	}
	return strings.Compare(a, b)
}

// compareNumbers orders two decimal numbers of any length without leading zeros.
func compareNumbers(a, b string) int {
	return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
}

func isNumber(s string) bool { return s != "" && strings.IndexFunc(s, isNotDigit) < 0 }

func hasLeadingZero(s string) bool { return len(s) > 1 && s[0] == '0' }

func isNotDigit(r rune) bool { return r < '0' || r > '9' }

func isNotIdentifierRune(r rune) bool {
	return r != '-' && isNotDigit(r) && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z')
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
