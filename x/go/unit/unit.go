// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package unit holds the units of measure that Synnax knows, and finds the one that a
// text names.
package unit

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/synnaxlabs/x/set"
)

// minAnyCase is the fewest characters of a text that Find reads without regard to case.
// A shorter one is too often something else, such as NA.
const minAnyCase = 3

// variants replaces the characters that people type in place of the ones in the list.
var variants = strings.NewReplacer(
	"\u03bc", "µ", // The Greek letter, for the micro sign.
	"\u2126", "Ω", // The ohm sign, for the Greek letter.
	"^2", "²",
	"^3", "³",
)

// Find returns the unit that text names, by its symbol, an alias, or its name. A text
// of
// three or more characters matches in any case when only one unit fits, except that a
// first m or M keeps its case unless the whole text is in capitals, because it tells
// milli from mega. Find returns false for text that names no unit, or that could name
// two, such as C.
func Find(text string) (Unit, bool) {
	text = variants.Replace(strings.TrimSpace(text))
	if u, ok := index.exact[text]; ok {
		return u, true
	}
	if utf8.RuneCountInString(text) < minAnyCase {
		return Unit{}, false
	}
	folded := strings.ToLower(text)
	if folded[0] == 'm' && text != strings.ToUpper(text) &&
		!index.prefixed.Contains(text[:1]+folded[1:]) {
		return Unit{}, false
	}
	u, ok := index.folded[folded]
	return u, ok
}

// Differ reports whether a and b name two units in which one number means two things.
// It returns false when either names no unit that Synnax knows, and when a loose use of
// either can mean the other, such as lb and lbf.
func Differ(a, b string) bool {
	ua, okA := Find(a)
	ub, okB := Find(b)
	if !okA || !okB {
		return false
	}
	return !slices.ContainsFunc(meanings(ua), func(m Unit) bool {
		return slices.ContainsFunc(meanings(ub), m.equivalent)
	})
}

// meanings returns u and each unit that people also write with its symbol.
func meanings(u Unit) []Unit { return append([]Unit{u}, index.loose[u.Symbol]...) }

func (u Unit) equivalent(other Unit) bool {
	return u.Kind == other.Kind && u.Zero == other.Zero &&
		u.Factor*other.Divisor == other.Factor*u.Divisor
}

type lookup struct {
	// exact maps each symbol and alias to its unit.
	exact map[string]Unit
	// folded maps each symbol, alias, and name in small letters to its unit, without
	// the ones that two units share.
	folded map[string]Unit
	// prefixed holds each of those texts with its first letter as the list has it.
	prefixed set.Set[string]
	// loose maps a symbol to the other units that people write with it.
	loose map[string][]Unit
}

var index = newLookup()

func newLookup() lookup {
	l := lookup{
		exact:    make(map[string]Unit),
		folded:   make(map[string]Unit),
		prefixed: make(set.Set[string]),
		loose:    make(map[string][]Unit),
	}
	shared := make(set.Set[string])
	for _, u := range Units() {
		texts := append([]string{u.Symbol}, u.Aliases...)
		for _, text := range texts {
			l.exact[text] = u
		}
		for _, text := range append(texts, u.Name, strings.ToLower(u.Name)) {
			folded := strings.ToLower(text)
			if other, ok := l.folded[folded]; ok && other.Symbol != u.Symbol {
				shared.Add(folded)
			}
			l.folded[folded] = u
			_, size := utf8.DecodeRuneInString(folded)
			_, first := utf8.DecodeRuneInString(text)
			l.prefixed.Add(text[:first] + folded[size:])
		}
		for _, symbol := range u.Loose {
			l.loose[symbol] = append(l.loose[symbol], u)
		}
	}
	for text := range shared {
		delete(l.folded, text)
	}
	return l
}
