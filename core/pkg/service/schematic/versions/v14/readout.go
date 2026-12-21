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

	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	text "github.com/synnaxlabs/x/text/versions/v0"
)

// borderWidth is the width of the border at the left and right of a readout, in pixels.
// A string display and a state indicator stored it in their inline size, and a value
// and a readout do not.
const borderWidth = 2

// readoutNode returns the readout node that a stored value, string display, or state
// indicator becomes, which draws as the old node did. It returns false for another
// node. It drops the options of a state indicator, which InternStates links as an
// enumeration.
func readoutNode(
	ctx context.Context,
	old v13.NodeConfig,
) (ReadoutNodeConfig, bool, error) {
	var (
		n         ReadoutNodeConfig
		labeled   v13.LabeledConfig
		staleness v13.StalenessConfig
	)
	n.SetDefaults()
	switch v := old.Variant.(type) {
	case v13.ValueNodeConfig:
		labeled, staleness = v.LabeledConfig, v.StalenessConfig
		n.NumericTelemConfig = v.NumericTelemConfig
		n.StrokeColor = fixed(v.StrokeColor)
		n.TextColor = fixed(v.TextColor)
		n.FillColor = fixed(v.FillColor)
		n.Redline = v.Redline
		n.Units = v.Units
		n.InlineSize = v.InlineSize
		n.Level = v.Level
	case v13.StringDisplayNodeConfig:
		labeled, staleness = v.LabeledConfig, v.StalenessConfig
		n.Channel = v.Channel
		n.StrokeColor = fixed(v.StrokeColor)
		n.TextColor = fixed(v.TextColor)
		n.InlineSize = contentSize(v.InlineSize)
		n.Level = v.Level
	case v13.StateIndicatorNodeConfig:
		labeled, staleness = v.LabeledConfig, v.StalenessConfig
		// The old node drew its handles as if it faced left.
		labeled.Orientation = spatial.OuterLocationLeft
		n.Channel = v.Channel
		n.StrokeColor = fixed(v.StrokeColor)
		n.InlineSize = contentSize(v.InlineSize)
		// With no size, a state indicator drew at the medium size.
		n.Level = text.LevelH4
		if level, ok := levels[v.Size]; ok {
			n.Level = level
		}
	default:
		return ReadoutNodeConfig{}, false, nil
	}
	var err error
	if n.LabeledConfig, err = MigrateLabeledConfig(ctx, labeled); err != nil {
		return ReadoutNodeConfig{}, false, err
	}
	if n.StalenessConfig, err = MigrateStalenessConfig(ctx, staleness); err != nil {
		return ReadoutNodeConfig{}, false, err
	}
	return n, true, nil
}

// levels maps each size of a state indicator to the level of text it drew, whose
// readout has the same height.
var levels = map[v13.ComponentSize]text.Level{
	v13.ComponentSizeTiny:   text.LevelSmall,
	v13.ComponentSizeSmall:  text.LevelH5,
	v13.ComponentSizeMedium: text.LevelH4,
	v13.ComponentSizeLarge:  text.LevelH3,
	v13.ComponentSizeHuge:   text.LevelH2,
}

// contentSize takes the border out of an inline size, down to the smallest one that a
// readout stores.
func contentSize(inlineSize uint16) uint16 {
	return max(inlineSize, borderWidth+1) - borderWidth
}
