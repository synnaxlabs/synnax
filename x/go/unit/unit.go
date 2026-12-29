// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package unit holds the units of measure that Synnax knows, and finds the one that a
// text names. gen.go writes the same table for TypeScript.
package unit

//go:generate go run gen.go

import (
	"iter"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/synnaxlabs/x/set"
)

// Kind is a quantity, such as pressure. Only units of one kind convert into each other.
type Kind string

// Unit is a unit of measure. Units are comparable.
type Unit struct {
	// Symbol is the unit as Synnax shows it, such as psi.
	Symbol string
	// Name is the unit in words, such as Pounds per square inch.
	Name string
	// Kind is the quantity that the unit measures.
	Kind Kind
	// Factor and Offset turn a value into the base unit of the kind, which is
	// Factor * value + Offset. Factor is above zero.
	Factor float64
	Offset float64
}

// Entry is a unit with the other texts that people write for it.
type Entry struct {
	Unit

	// Aliases name only this unit, such as degC for °C.
	Aliases []string
	// Loose are symbols of other units that people also write for this one, such as lb
	// for a pound of force.
	Loose []string
}

// All returns each unit that Synnax knows, grouped by kind.
func All() iter.Seq[Entry] { return slices.Values(table) }

// minCapitals is the fewest characters of a text in capitals that Find reads as a unit
// in small letters. A shorter one is too often something else, such as NA.
const minCapitals = 3

// variants replaces the characters that people type in place of the ones in the table.
var variants = strings.NewReplacer(
	"\u03bc", "µ", // The Greek letter, for the micro sign.
	"\u2126", "Ω", // The ohm sign, for the Greek letter.
	"^2", "²",
	"^3", "³",
)

// Find returns the unit that text names, by its symbol or by an alias. Letters keep
// their case, since mPa and MPa are two units. A text of three or more characters in
// capitals, as many PLCs write units, also matches when only one unit fits. Find
// returns false for text that names no unit, or that could name two, such as C.
func Find(text string) (Unit, bool) {
	text = variants.Replace(strings.TrimSpace(text))
	if u, ok := index.exact[text]; ok {
		return u, true
	}
	if utf8.RuneCountInString(text) < minCapitals || text != strings.ToUpper(text) {
		return Unit{}, false
	}
	u, ok := index.capitals[text]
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
func meanings(u Unit) []Unit { return append(index.loose[u.Symbol], u) }

func (u Unit) equivalent(other Unit) bool {
	return u.Kind == other.Kind && u.Factor == other.Factor && u.Offset == other.Offset
}

type lookup struct {
	// exact maps each symbol and alias to its unit.
	exact map[string]Unit
	// capitals maps each symbol and alias in capitals to its unit, without the ones
	// that two units share.
	capitals map[string]Unit
	// loose maps a symbol to the other units that people write with it.
	loose map[string][]Unit
}

var index = newLookup()

func newLookup() lookup {
	l := lookup{
		exact:    make(map[string]Unit),
		capitals: make(map[string]Unit),
		loose:    make(map[string][]Unit),
	}
	shared := make(set.Set[string])
	for e := range All() {
		for _, text := range append([]string{e.Symbol}, e.Aliases...) {
			l.exact[text] = e.Unit
			upper := strings.ToUpper(text)
			if other, ok := l.capitals[upper]; ok && other != e.Unit {
				shared.Add(upper)
			}
			l.capitals[upper] = e.Unit
		}
		for _, symbol := range e.Loose {
			l.loose[symbol] = slices.Clip(append(l.loose[symbol], e.Unit))
		}
	}
	for text := range shared {
		delete(l.capitals, text)
	}
	return l
}
