// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package units

import "github.com/synnaxlabs/arc/types"

// Resolve returns the unit that a type or a literal names.
func Resolve(name string) (*types.Unit, bool) { return types.NamedUnit(name) }

// plainNanoseconds names ns on a whole number, since an i64 in a unit with the name ns
// is a timestamp in Arc.
const plainNanoseconds = "nsec"

// In returns the type t in the unit that text names in the rest of Synnax, or t with no
// unit for no text. A timestamp stays one. A unit with no size in Arc, such as °C or
// text that Synnax does not know, converts to no other unit.
func In(t types.Type, text string) types.Type {
	if types.IsTimestamp(t) {
		return t
	}
	t = types.WithUnit(t, types.ReadUnit(text))
	if types.IsTimestamp(t) {
		t.Unit.Name = plainNanoseconds
	}
	return t
}

// InUnitOf returns the type t in the unit of the type of. A timestamp stays one, and
// gives no unit.
func InUnitOf(t, of types.Type) types.Type {
	if of.Unit == nil || types.IsTimestamp(of) {
		return In(t, "")
	}
	return In(t, of.Unit.Name)
}
