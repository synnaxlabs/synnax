// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5

import (
	"context"

	"github.com/synnaxlabs/arc/formatter"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/gorp/migrate"
	v4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
)

// HoistArc returns a with each variable that its text declares below another line of a
// stage or sequence moved to the top of that stage or sequence. A text that does not
// parse (v4.ParseStored) stays as it is.
func HoistArc(a Arc) Arc {
	return rewriteText(a, func(src string) string {
		_, cfg, diag := v4.ParseStored(src)
		if diag != nil {
			return src
		}
		src = formatter.SplitBodyLines(src, noStep, cfg)
		return formatter.HoistDeclarations(src, noStep, cfg)
	})
}

// noStep reports that no call of a module is a step, as in each stable release.
func noStep(parser.Name) bool { return false }

// HoistMigration runs HoistArc on every stored Arc.
var HoistMigration = migrate.NewEntry(
	"v63_hoist_declarations",
	func(_ context.Context, a Arc) (Arc, error) { return HoistArc(a), nil },
)
