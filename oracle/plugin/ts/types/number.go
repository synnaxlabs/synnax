// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types

import (
	"strings"

	"github.com/synnaxlabs/oracle/resolution"
)

// The TypeScript-only primitives that a `@ts type "number"` override on an integer
// becomes: a safe integer, and a non-negative one for an unsigned base.
const (
	safeInt  = "safe_int"
	safeUint = "safe_uint"
)

// isPrimitive reports whether name is an Oracle primitive or a TypeScript-only one.
func isPrimitive(name string) bool {
	return resolution.IsPrimitive(name) || name == safeInt || name == safeUint
}

// numberOverride returns the primitive that the `@ts type` override generates for a
// value of ref, or for each element when ref is an array. A "number" override on an
// integer keeps it an integer.
func numberOverride(
	override string,
	ref resolution.TypeRef,
	table *resolution.Table,
) string {
	if ref.Name == "Array" && len(ref.TypeArgs) == 1 {
		ref = ref.TypeArgs[0]
	}
	base := resolution.PrimitiveBase(ref, table)
	if override != "number" || !resolution.IsNumberPrimitive(base) ||
		strings.HasPrefix(base, "float") {
		return override
	}
	if strings.HasPrefix(base, "uint") {
		return safeUint
	}
	return safeInt
}
