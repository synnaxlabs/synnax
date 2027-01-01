// Copyright 2026 Synnax Labs, Inc.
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
	"math"

	servicecolor "github.com/synnaxlabs/synnax/pkg/service/color/versions/v0"
	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	vis "github.com/synnaxlabs/synnax/pkg/service/vis/versions/v0"
	xcolor "github.com/synnaxlabs/x/color/versions/v2"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	text "github.com/synnaxlabs/x/text/versions/v0"
)

func migrateGauge(
	ctx context.Context,
	v v13.GaugeNodeConfig,
) (NodeConfigVariant, error) {
	var n GaugeNodeConfig
	n.SetDefaults()
	labeled, err := MigrateLabeledConfig(ctx, v.LabeledConfig)
	if err != nil {
		return nil, err
	}
	n.LabeledConfig = labeled
	n.GaugeConfig = migrateReading(
		v.NumericTelemConfig, v.StalenessConfig, v.Bounds, v.Units, v.StrokeColor,
	)
	n.BarWidth = new(max(v.BarWidth, 1))
	n.Shape = GaugeShapeThreeQuarters
	n.Size = gaugeSize(v.Level)
	return n, nil
}

// gaugeSize returns the size whose width is the closest to the width that a gauge of
// level l had.
func gaugeSize(l text.Level) ComponentSize {
	switch l {
	case text.LevelH1:
		return ComponentSizeHuge
	case text.LevelH2:
		return ComponentSizeLarge
	case text.LevelH3, text.LevelH4:
		return ComponentSizeMedium
	case text.LevelP, text.LevelSmall, text.LevelTiny:
		return ComponentSizeTiny
	case text.LevelH5:
	default:
	}
	return ComponentSizeSmall
}

// migrateScale lifts a v13 scale to v14, which draws the number of a scale before its
// bar. MigrateNode moves the node by scaleShift, so the bar stays where it was.
func migrateScale(
	ctx context.Context,
	v v13.ScaleNodeConfig,
) (NodeConfigVariant, error) {
	var n ScaleNodeConfig
	n.SetDefaults()
	labeled, err := MigrateLabeledConfig(ctx, v.LabeledConfig)
	if err != nil {
		return nil, err
	}
	n.LabeledConfig = labeled
	n.GaugeConfig = migrateReading(
		v.NumericTelemConfig, v.StalenessConfig, v.Bounds, v.Units, v.LevelColor,
	)
	if v.LevelHidden {
		n.BarColor = fixed(&xcolor.Color{})
	}
	across, along := v.Dimensions.Width, v.Dimensions.Height
	if lies(v.Orientation) {
		across, along = along, across
	}
	n.BarWidth = new(pixels(across))
	n.Length = pixels(along)
	n.ScaleHidden = v.ScaleHidden
	n.ValueHidden = v.CaretHidden
	return n, nil
}

// migrateReading returns what a gauge and a scale share. An absent color drew the first
// series color, so it becomes a reference to that color.
func migrateReading(
	numeric v13.NumericTelemConfig,
	staleness v13.StalenessConfig,
	bounds spatial.Bounds,
	units string,
	color *xcolor.Color,
) vis.GaugeConfig {
	ref := fixed(color)
	if ref == nil {
		ref = &servicecolor.Ref{
			Variant: servicecolor.NamedRef{Key: servicecolor.Series1},
		}
	}
	return vis.GaugeConfig{
		NumericTelemConfig: migrateNumeric(numeric),
		StalenessTimeout:   vis.MigrateStalenessTimeout(staleness.StalenessTimeout),
		Bounds:             spatial.Endpoints(bounds),
		Units:              units,
		BarColor:           ref,
	}
}

// lies returns whether the bar of a scale with orientation o goes from left to right.
func lies(o spatial.OuterLocation) bool {
	return o == spatial.OuterLocationLeft || o == spatial.OuterLocationRight
}

func pixels(v float64) uint16 {
	return uint16(min(max(math.Round(v), 1), math.MaxUint16))
}

// gutter is the room that a v13 scale kept beside its bar for the ticks, in pixels.
const gutter = 26

// Where the bar of a v14 scale of medium size starts in its node, in pixels. They equal
// the bar of Straight in pluto/src/vis/gauge/aether/straight.ts.
var (
	standingBar            = spatial.XY{X: 48, Y: 30}
	standingBarWithNoValue = spatial.XY{X: 48, Y: 8}
	lyingBar               = spatial.XY{X: 16, Y: 40}
	lyingBarWithNoValue    = spatial.XY{X: 16, Y: 10}
)

// scaleShift returns how far the node of v moves, so its bar stays where it was.
func scaleShift(v v13.ScaleNodeConfig) spatial.XY {
	// The ticks sat on one of two sides of the bar. The top of a bar that stands meant
	// its left, and the left of one that lies meant its top.
	var before float64
	isBefore := v.Side == spatial.OuterLocationLeft ||
		v.Side == spatial.OuterLocationTop
	if isBefore && !v.ScaleHidden {
		before = gutter
	}
	if lies(v.Orientation) {
		bar := lyingBar
		if v.CaretHidden {
			bar = lyingBarWithNoValue
		}
		return spatial.XY{X: -bar.X, Y: before - bar.Y}
	}
	bar := standingBar
	if v.CaretHidden {
		bar = standingBarWithNoValue
	}
	return spatial.XY{X: before - bar.X, Y: -bar.Y}
}
