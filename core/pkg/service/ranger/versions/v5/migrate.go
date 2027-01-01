// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v5 holds the version 5 format of a stored range, which is the current format.
// Its migration stores each range color as a color reference.
package v5

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	color "github.com/synnaxlabs/synnax/pkg/service/color/versions/v0"
	v4 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// MigrateRange lifts a v4 range to v5, which stores its color as a reference. A color
// becomes a fixed color, and an absent color stays absent.
func MigrateRange(ctx context.Context, old v4.Range) (Range, error) {
	r, err := autoMigrateRange(ctx, old)
	if err != nil {
		return Range{}, err
	}
	if old.Color != nil {
		r.Color = &color.Ref{Variant: color.FixedRef{Value: *old.Color}}
	}
	return r, nil
}

// Migration lifts stored ranges from v4 to v5.
var Migration = migrate.NewEntry("v63_color_ref", MigrateRange)

// NameMigration corrects the name of each stored range that breaks the rule of
// resource.Name.
var NameMigration = resource.NewNameMigration[Key](
	"Range",
	func(r *Range) string { return r.Name },
	func(r *Range, name string) { r.Name = name },
)
