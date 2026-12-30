// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package units

import (
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/unit"
)

// shared lists the units whose sizes come from the units of the rest of Synnax, by
// dimensions. Temperature holds only units that start at absolute zero, since a unit of
// Arc has no offset.
var shared = map[types.Dimensions][]string{
	types.DimTime: {"ns", "us", "ms", "s", "min", "h", "d"},
	types.DimLength: {
		"fm", "pm", "nm", "um", "mm", "cm", "dm", "m", "km", "in", "ft", "yd", "mi",
		"nmi", "meter",
	},
	types.DimMass: {"fg", "pg", "ng", "ug", "mg", "g", "kg", "lb", "oz"},
	types.DimPressure: {
		"pPa", "nPa", "uPa", "mPa", "Pa", "kPa", "MPa", "GPa", "bar", "mbar", "psi",
		"atm", "torr",
	},
	types.DimFrequency:   {"Hz", "hz", "kHz", "khz", "MHz", "mhz", "GHz", "ghz"},
	types.DimVoltage:     {"fV", "pV", "nV", "uV", "mV", "V", "kV", "MV"},
	types.DimCurrent:     {"fA", "pA", "nA", "uA", "mA", "A", "kA", "MA"},
	types.DimTemperature: {"fK", "pK", "nK", "uK", "mK", "K", "kK"},
	types.DimAngle:       {"rad", "deg", "rev"},
	types.DimData:        {"bit", "byte", "KiB", "MiB", "GiB"},
	types.DimCount:       {"count", "samples"},
	types.DimNone:        {"pct", "percent"},
}

// own holds the units that the rest of Synnax refuses, because their names also mean
// another size: ton is 1,000 kg and not 2,000 lb, and the others count 1,024 bytes and
// not 1,000.
var own = map[string]types.Unit{
	"ton": {Dimensions: types.DimMass, Scale: 1000, Name: "ton"},
	"KB":  {Dimensions: types.DimData, Scale: 8 * 1024, Name: "KB"},
	"MB":  {Dimensions: types.DimData, Scale: 8 * 1024 * 1024, Name: "MB"},
	"GB":  {Dimensions: types.DimData, Scale: 8 * 1024 * 1024 * 1024, Name: "GB"},
}

// registry maps each unit name to its dimensions, its scale to the base unit of its
// dimensions, and its display name.
var registry = newRegistry()

func newRegistry() map[string]types.Unit {
	units := lo.Assign(own)
	for dimensions, names := range shared {
		for _, name := range names {
			units[name] = newUnit(lo.Must(unit.Find(name)), dimensions, name)
		}
	}
	return units
}

func newUnit(u unit.Unit, dimensions types.Dimensions, name string) types.Unit {
	// The time of Arc counts nanoseconds, and the shared list counts seconds.
	perBase := 1.0
	if dimensions == types.DimTime {
		perBase = 1e9
	}
	return types.Unit{
		Dimensions: dimensions,
		Scale:      u.Factor * perBase / u.Divisor,
		Name:       name,
	}
}

// bySymbol maps the symbol of each unit in the shared list to its unit here.
var bySymbol = newSymbols()

func newSymbols() map[string]types.Unit {
	symbols := make(map[string]types.Unit)
	byKind := make(map[unit.Kind]types.Dimensions)
	for dimensions, names := range shared {
		for _, name := range names {
			u := lo.Must(unit.Find(name))
			byKind[u.Kind] = dimensions
			if _, ok := symbols[u.Symbol]; !ok {
				symbols[u.Symbol] = registry[name]
			}
		}
	}
	// The other temperatures have another zero than K.
	delete(byKind, unit.KindTemperature)
	for _, u := range unit.Units() {
		if _, ok := symbols[u.Symbol]; ok {
			continue
		}
		symbols[u.Symbol] = types.Unit{Name: u.Symbol}
		if dimensions, ok := byKind[u.Kind]; ok {
			symbols[u.Symbol] = newUnit(u, dimensions, u.Symbol)
		}
	}
	return symbols
}

// Resolve finds a unit by name. It returns the unit and true if found, or a pointer to
// a zero Unit and false if not found.
func Resolve(name string) (*types.Unit, bool) {
	u, ok := registry[name]
	return &u, ok
}

// In returns the numeric type t in the unit that text names in the rest of Synnax, such
// as pct for %, or t with no unit when text names none. A unit whose size Arc cannot
// hold, such as °C or psig, has no scale, so it converts to no other unit.
func In(t types.Type, text string) types.Type {
	shared, ok := unit.Find(text)
	if !ok {
		return types.WithUnit(t, nil)
	}
	u := bySymbol[shared.Symbol]
	// An i64 in a unit with the name ns is a timestamp in Arc.
	if t.Kind == types.KindI64 && u.Name == types.TimeStamp().Unit.Name {
		u.Name = shared.Name
	}
	return types.WithUnit(t, &u)
}
