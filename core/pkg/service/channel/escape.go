// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"strings"

	"github.com/synnaxlabs/x/validate"
)

// EscapeName returns name with each character that an identifier cannot hold as '_'. It
// puts '_' before a first digit, and returns "_" for an empty name.
func EscapeName(name string) string {
	if validate.IsIdentifier(name) {
		return name
	}
	escaped := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, name)
	if !validate.IsIdentifier(escaped) {
		return "_" + escaped
	}
	return escaped
}
