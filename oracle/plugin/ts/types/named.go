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
	"fmt"

	"github.com/synnaxlabs/oracle/domain/doc"
)

// namedSchema exports the schema that the const <value>Schema holds as value, typed as
// the interface <tsName>Z. A declaration emitter writes an inferred Zod type out in
// full, together with the full type of each schema it holds. It writes an interface by
// name, so the declarations of the schemas that hold this one stay small.
func namedSchema(tsName, value, docText string) string {
	typeName := tsName + "Z"
	out := fmt.Sprintf(
		"type %sSchema = typeof %sSchema;\nexport interface %s extends %sSchema {}\n",
		typeName, value, typeName, typeName,
	)
	if d := doc.FormatTS(tsName, docText); d != "" {
		out += d + "\n"
	}
	return out + fmt.Sprintf("export const %s: %s = %sSchema;", value, typeName, value)
}

// hasGetter reports whether a field reaches its schema through a getter. The getter
// can refer back to the schema that holds it, and an interface cannot extend a type
// that refers to the interface.
func hasGetter(fields ...[]fieldData) bool {
	for _, fs := range fields {
		for _, f := range fs {
			if f.IsSelfRef {
				return true
			}
		}
	}
	return false
}
