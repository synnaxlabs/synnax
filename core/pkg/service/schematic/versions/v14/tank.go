// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v14

import (
	"context"

	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
)

// migrateTank lifts a v13 tank to v14, which shows a readout in place of the caret;
// placeItems puts it on the side of the caret. Every v14 scale has the same look, so
// the axis color, the text color, and the text size go.
func migrateTank(
	ctx context.Context,
	v v13.TankNodeConfig,
) (NodeConfigVariant, error) {
	var n TankNodeConfig
	n.SetDefaults()
	labeled, err := MigrateLabeledConfig(ctx, v.LabeledConfig)
	if err != nil {
		return nil, err
	}
	n.LabeledConfig = labeled
	n.BoundedTelemConfig = migrateReading(
		v13.NumericTelemConfig{
			Channel:        v.Channel,
			RollingAverage: v.RollingAverage,
			Precision:      v.Precision,
			Notation:       v.Notation,
		},
		v.StalenessTimeout,
		v.Bounds,
		v.Units,
	)
	n.StrokeColor = fixed(v.StrokeColor)
	n.FillColor = fixed(v.FillColor)
	n.LevelColor = fixed(v.LevelColor)
	n.LevelHidden = v.LevelHidden
	n.Dimensions = v.Dimensions
	n.BorderRadius = v.BorderRadius
	n.ReadoutVisible = v.CaretVisible
	n.ScaleVisible = v.ScaleVisible
	// A hidden scale keeps the v14 side: v13 stored left on a tank that nobody changed.
	if v.ScaleVisible && isBefore(v.Side) {
		n.ScaleSide = spatial.XLocationLeft
	}
	return n, nil
}

// isBefore returns whether the ticks of a v13 scale with side s sat to the left of a
// bar that stands, or over one that lies. The top of a bar that stands meant its left,
// and the left of one that lies meant its top.
func isBefore(s spatial.OuterLocation) bool {
	return s == spatial.OuterLocationLeft || s == spatial.OuterLocationTop
}
