// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v14 holds the version 14 format of a schematic, which is the current format.
// The Core stores and exports schematics in it, and its migration upgrades version 13
// schematics to it.
package v14

import (
	"context"

	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	v13 "github.com/synnaxlabs/synnax/pkg/service/schematic/versions/v13"
	vis "github.com/synnaxlabs/synnax/pkg/service/vis/versions/v0"
	xcolor "github.com/synnaxlabs/x/color/versions/v2"
	spatial "github.com/synnaxlabs/x/spatial/versions/v0"
	telem "github.com/synnaxlabs/x/telem/versions/v0"
)

// telemNode returns the v14 node of a stored button, input, select, setpoint, or gauge,
// or false for another node. It drops the options of a select, which InternStates links
// as an enumeration.
func telemNode(
	ctx context.Context,
	old v13.NodeConfig,
) (NodeConfigVariant, bool, error) {
	switch v := old.Variant.(type) {
	case v13.ButtonNodeConfig:
		labeled, control, err := migrateControl(ctx, v.LabeledConfig, v.Control)
		if err != nil {
			return nil, false, err
		}
		return ButtonNodeConfig{ButtonSymbolConfig: ButtonSymbolConfig{
			LabeledConfig: labeled,
			ButtonConfig: vis.ButtonConfig{
				CommandConfig: vis.CommandConfig{
					CommandChannel: v.CommandChannel,
					OnClickDelay:   v.OnClickDelay,
					FillColor:      fixed(v.FillColor),
				},
				Mode: vis.ButtonMode(v.Mode),
			},
			Size:    v.Size,
			Control: control,
		}}, true, nil
	case v13.InputNodeConfig:
		labeled, control, err := migrateControl(ctx, v.LabeledConfig, v.Control)
		if err != nil {
			return nil, false, err
		}
		return InputNodeConfig{InputSymbolConfig: InputSymbolConfig{
			LabeledConfig: labeled,
			SettableConfig: migrateSettable(
				v.CommandChannel, v.StateChannel, v.OnClickDelay, v.StalenessTimeout,
				v.FillColor, v.Disabled,
			),
			Size:       v.Size,
			Dimensions: v.Dimensions,
			Control:    control,
			InlineSize: v.InlineSize,
		}}, true, nil
	case v13.SelectNodeConfig:
		labeled, control, err := migrateControl(ctx, v.LabeledConfig, v.Control)
		if err != nil {
			return nil, false, err
		}
		return SelectNodeConfig{SelectSymbolConfig: SelectSymbolConfig{
			LabeledConfig: labeled,
			SelectConfig: vis.SelectConfig{SettableConfig: migrateSettable(
				v.CommandChannel, v.StateChannel, v.OnClickDelay, v.StalenessTimeout,
				v.FillColor, v.Disabled,
			)},
			Size:       v.Size,
			Control:    control,
			InlineSize: v.InlineSize,
		}}, true, nil
	case v13.SetpointNodeConfig:
		labeled, control, err := migrateControl(ctx, v.LabeledConfig, v.Control)
		if err != nil {
			return nil, false, err
		}
		return SetpointNodeConfig{SetpointSymbolConfig: SetpointSymbolConfig{
			LabeledConfig: labeled,
			SetpointConfig: vis.SetpointConfig{
				SettableConfig: migrateSettable(
					v.CommandChannel,
					v.StateChannel,
					v.OnClickDelay,
					v.StalenessTimeout,
					v.FillColor,
					v.Disabled,
				),
				Units: v.Units,
			},
			Size:       v.Size,
			Dimensions: v.Dimensions,
			Control:    control,
			InlineSize: v.InlineSize,
		}}, true, nil
	case v13.GaugeNodeConfig:
		labeled, err := MigrateLabeledConfig(ctx, v.LabeledConfig)
		if err != nil {
			return nil, false, err
		}
		telem, err := autoMigrateV13NumericTelemConfigToVisNumericTelemConfig(
			ctx, v.NumericTelemConfig,
		)
		if err != nil {
			return nil, false, err
		}
		return GaugeNodeConfig{GaugeSymbolConfig: GaugeSymbolConfig{
			LabeledConfig:      labeled,
			NumericTelemConfig: telem,
			StalenessConfig: vis.StalenessConfig{
				StalenessTimeout: v.StalenessTimeout,
			},
			StrokeColor: fixed(v.StrokeColor),
			Bounds:      spatial.Endpoints(v.Bounds),
			BarWidth:    v.BarWidth,
			Units:       v.Units,
			Level:       v.Level,
		}}, true, nil
	}
	return nil, false, nil
}

func migrateControl(
	ctx context.Context,
	oldLabeled v13.LabeledConfig,
	oldControl v13.ControlStateConfig,
) (LabeledConfig, ControlStateConfig, error) {
	labeled, err := MigrateLabeledConfig(ctx, oldLabeled)
	if err != nil {
		return LabeledConfig{}, ControlStateConfig{}, err
	}
	control, err := MigrateControlStateConfig(ctx, oldControl)
	return labeled, control, err
}

func migrateSettable(
	command, state channel.Key,
	onClickDelay, stalenessTimeout telem.TimeSpan,
	fill *xcolor.Color,
	disabled bool,
) vis.SettableConfig {
	return vis.SettableConfig{
		CommandConfig: vis.CommandConfig{
			CommandChannel: command,
			OnClickDelay:   onClickDelay,
			FillColor:      fixed(fill),
		},
		StalenessConfig: vis.StalenessConfig{StalenessTimeout: stalenessTimeout},
		StateChannel:    state,
		Disabled:        disabled,
	}
}
