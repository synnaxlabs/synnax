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
	"unicode/utf8"

	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	servicetext "github.com/synnaxlabs/synnax/pkg/service/text/versions/v0"
	vis "github.com/synnaxlabs/synnax/pkg/service/vis/versions/v0"
	color "github.com/synnaxlabs/x/color/versions/v3"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	text "github.com/synnaxlabs/x/text/versions/v0"
)

const (
	// borderWidth is the width of the border at the left and right of a readout, in
	// pixels. A string display and a state indicator stored it in their inline size,
	// and a value and a readout do not.
	borderWidth = 2
	// defaultValueWidth is the inline size of a value that nobody resized.
	defaultValueWidth = 70
	// unitsPadding is the space around the units of a value, in pixels.
	unitsPadding = 12
	// unitsAdvance is the mean width of a character of units, as a part of its font
	// size.
	unitsAdvance = 0.6
)

// readoutNode returns the readout node that a stored value, string display, or state
// indicator becomes, at the same place and with its side handles at the same height. It
// returns false for another node. It drops the options of a state indicator, which
// InternStates links as an enumeration.
func readoutNode(
	ctx context.Context,
	old v13.NodeConfig,
) (ReadoutNodeConfig, bool, error) {
	var (
		n         ReadoutNodeConfig
		labeled   v13.LabeledConfig
		staleness v13.StalenessConfig
		err       error
	)
	n.SetDefaults()
	switch v := old.Variant.(type) {
	case v13.ValueNodeConfig:
		labeled, staleness = v.LabeledConfig, v.StalenessConfig
		if err = setValue(ctx, &n, v); err != nil {
			return ReadoutNodeConfig{}, false, err
		}
	case v13.StringDisplayNodeConfig:
		labeled, staleness = v.LabeledConfig, v.StalenessConfig
		n.Channel = v.Channel
		n.StrokeColor = fixed(v.StrokeColor)
		n.TextColor = fixed(v.TextColor)
		n.InlineSize = new(contentSize(v.InlineSize))
		n.TextStyle = servicetext.FromCanvasLevel(v.Level)
	case v13.StateIndicatorNodeConfig:
		labeled, staleness = v.LabeledConfig, v.StalenessConfig
		// The old node drew its handles as if it faced left.
		labeled.Orientation = spatial.OuterLocationLeft
		n.Channel = v.Channel
		n.StrokeColor = fixed(v.StrokeColor)
		n.InlineSize = new(contentSize(v.InlineSize))
		n.TextStyle = servicetext.FromPageLevel(stateLevel(v.Size))
	default:
		return ReadoutNodeConfig{}, false, nil
	}
	if n.LabeledConfig, err = MigrateLabeledConfig(ctx, labeled); err != nil {
		return ReadoutNodeConfig{}, false, err
	}
	n.StalenessTimeout = vis.MigrateStalenessTimeout(staleness.StalenessTimeout)
	return n, true, nil
}

// setValue sets the telemetry, the colors, and the size of n to those of the value v.
func setValue(
	ctx context.Context,
	n *ReadoutNodeConfig,
	v v13.ValueNodeConfig,
) (err error) {
	if n.NumericTelemConfig, err = autoMigrateV13NumericTelemConfigToVisNumericTelemConfig(
		ctx,
		v.NumericTelemConfig,
	); err != nil {
		return err
	}
	if n.Redline, err = color.MigrateScale(ctx, v.Redline); err != nil {
		return err
	}
	n.StrokeColor = fixed(v.StrokeColor)
	n.TextColor = fixed(v.TextColor)
	// v13 painted the fill of a value with bands only below the lowest one, and a
	// readout paints its fill behind every value.
	if len(v.Redline.Bands) == 0 {
		n.FillColor = fixed(v.FillColor)
	}
	n.Units = v.Units
	n.InlineSize = valueWidth(v)
	n.TextStyle = servicetext.FromCanvasLevel(v.Level)
	return nil
}

// stateLevel returns the level of text that a state indicator of size s drew, whose
// readout has the same height above its strip. A size that is not valid drew as medium.
func stateLevel(s v13.ComponentSize) text.Level {
	switch s {
	case v13.ComponentSizeTiny:
		return text.LevelSmall
	case v13.ComponentSizeSmall:
		return text.LevelH5
	case v13.ComponentSizeLarge:
		return text.LevelH3
	case v13.ComponentSizeHuge:
		return text.LevelH2
	case v13.ComponentSizeMedium:
	default:
	}
	return text.LevelH4
}

// contentSize takes the border out of an inline size, down to the smallest one that a
// readout stores.
func contentSize(inlineSize uint16) uint16 {
	return max(inlineSize, borderWidth+1) - borderWidth
}

// unitsSizes maps the level of a value to the font size of its units, in pixels.
var unitsSizes = map[text.Level]float64{
	text.LevelH1:    27,
	text.LevelH2:    21,
	text.LevelH3:    16,
	text.LevelH4:    14,
	text.LevelH5:    13,
	text.LevelP:     12,
	text.LevelSmall: 12,
}

// valueWidth returns the inline size of the readout that a value becomes. A value that
// nobody resized takes its width from its format. Another value stored the width of its
// number alone, so valueWidth adds an estimate of the width of its units.
func valueWidth(v v13.ValueNodeConfig) *uint16 {
	if v.InlineSize == defaultValueWidth {
		return nil
	}
	width := max(float64(v.InlineSize), 1)
	if v.Units != "" {
		chars := float64(utf8.RuneCountInString(v.Units))
		width += math.Round(chars*unitsAdvance*unitsSizes[v.Level]) + unitsPadding
	}
	return new(uint16(min(width, math.MaxUint16)))
}
