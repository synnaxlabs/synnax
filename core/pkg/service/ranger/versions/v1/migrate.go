// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the frozen version 1 format of a stored range. Its migration moves
// stored colors to a nullable layout.
package v1

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	v0 "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v0"
	color "github.com/synnaxlabs/x/color/versions/v0"
)

// Migration converts every range from the Orc value-color layout (Color stored inline)
// to the current nullable layout (Color a presence-flagged pointer). A zero stored
// color denoted "no color" under the value layout, so it maps to nil. It runs after the
// codec migration so it always reads the deterministic value-color encoding that
// migration leaves behind.
var Migration = migrate.NewEntry(
	"range_color_nullable",
	func(ctx context.Context, old v0.Range) (Range, error) {
		rng, err := autoMigrateRange(ctx, old)
		if err != nil {
			return Range{}, err
		}
		if old.Color != (color.Color{}) {
			rng.Color = &old.Color
		}
		return rng, nil
	},
)
