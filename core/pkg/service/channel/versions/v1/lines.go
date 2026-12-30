// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"context"

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/gorp/migrate"
)

// FixBodyLines returns src, a function body that a v0.62 Core stored, with its lines as
// parser.FixBodyLines puts them. A src that does not parse stays as it is.
func FixBodyLines(src string) string {
	fixed, _ := parser.FixBodyLines(src, StoredConfig(src))
	return fixed
}

// LineMigration runs FixBodyLines on each calculation. It runs after ParenMigration,
// since a space before a paren does not parse.
var LineMigration = migrate.NewEntry(
	"v63_calculation_lines",
	func(_ context.Context, c Channel) (Channel, error) {
		c.Expression = FixBodyLines(c.Expression)
		return c, nil
	},
)
