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
) (node NodeConfigVariant, ok bool, err error) {
	switch v := old.Variant.(type) {
	case v13.ButtonNodeConfig:
		node, err = migrateButton(ctx, v)
	case v13.InputNodeConfig:
		node, err = migrateInput(ctx, v)
	case v13.SelectNodeConfig:
		node, err = migrateSelect(ctx, v)
	case v13.SetpointNodeConfig:
		node, err = migrateSetpoint(ctx, v)
	case v13.GaugeNodeConfig:
		node, err = migrateGauge(ctx, v)
	default:
		return nil, false, nil
	}
	return node, err == nil, err
}

func migrateButton(
	ctx context.Context,
	v v13.ButtonNodeConfig,
) (NodeConfigVariant, error) {
	labeled, control, err := migrateControl(ctx, v.LabeledConfig, v.Control)
	if err != nil {
		return nil, err
	}
	// A v13 button shows no state, so it stores no timeout to keep.
	var staleness vis.StalenessConfig
	staleness.SetDefaults()
	return ButtonNodeConfig{
		LabeledConfig: labeled,
		SettableConfig: migrateSettable(
			v.CommandChannel,
			0,
			v.OnClickDelay,
			staleness.StalenessTimeout,
			v.FillColor,
		),
		Mode:    vis.ButtonMode(v.Mode),
		Size:    v.Size,
		Control: control,
	}, nil
}

func migrateInput(
	ctx context.Context,
	v v13.InputNodeConfig,
) (NodeConfigVariant, error) {
	labeled, control, err := migrateControl(ctx, v.LabeledConfig, v.Control)
	if err != nil {
		return nil, err
	}
	return InputNodeConfig{
		LabeledConfig: labeled,
		SettableConfig: migrateSettable(
			v.CommandChannel, v.StateChannel, v.OnClickDelay, v.StalenessTimeout,
			v.FillColor,
		),
		Disabled:   v.Disabled,
		Size:       v.Size,
		Dimensions: v.Dimensions,
		Control:    control,
		InlineSize: v.InlineSize,
	}, nil
}

func migrateSelect(
	ctx context.Context,
	v v13.SelectNodeConfig,
) (NodeConfigVariant, error) {
	labeled, control, err := migrateControl(ctx, v.LabeledConfig, v.Control)
	if err != nil {
		return nil, err
	}
	return SelectNodeConfig{
		LabeledConfig: labeled,
		SettableConfig: migrateSettable(
			v.CommandChannel, v.StateChannel, v.OnClickDelay, v.StalenessTimeout,
			v.FillColor,
		),
		Disabled:   v.Disabled,
		Size:       v.Size,
		Control:    control,
		InlineSize: v.InlineSize,
	}, nil
}

func migrateSetpoint(
	ctx context.Context,
	v v13.SetpointNodeConfig,
) (NodeConfigVariant, error) {
	labeled, control, err := migrateControl(ctx, v.LabeledConfig, v.Control)
	if err != nil {
		return nil, err
	}
	return SetpointNodeConfig{
		LabeledConfig: labeled,
		SettableConfig: migrateSettable(
			v.CommandChannel,
			v.StateChannel,
			v.OnClickDelay,
			v.StalenessTimeout,
			v.FillColor,
		),
		Disabled:   v.Disabled,
		Units:      v.Units,
		Size:       v.Size,
		Dimensions: v.Dimensions,
		Control:    control,
		InlineSize: v.InlineSize,
	}, nil
}

func migrateGauge(
	ctx context.Context,
	v v13.GaugeNodeConfig,
) (NodeConfigVariant, error) {
	labeled, err := MigrateLabeledConfig(ctx, v.LabeledConfig)
	if err != nil {
		return nil, err
	}
	numeric, err := autoMigrateV13NumericTelemConfigToVisNumericTelemConfig(
		ctx, v.NumericTelemConfig,
	)
	if err != nil {
		return nil, err
	}
	return GaugeNodeConfig{
		LabeledConfig:      labeled,
		NumericTelemConfig: numeric,
		StalenessTimeout:   vis.MigrateStalenessTimeout(v.StalenessTimeout),
		StrokeColor:        fixed(v.StrokeColor),
		Bounds:             spatial.Endpoints(v.Bounds),
		BarWidth:           v.BarWidth,
		Units:              v.Units,
		Level:              v.Level,
	}, nil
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
	if err != nil {
		return LabeledConfig{}, ControlStateConfig{}, err
	}
	return labeled, control, nil
}

func migrateSettable(
	command, state channel.Key,
	onClickDelay, stalenessTimeout telem.TimeSpan,
	fill *xcolor.Color,
) vis.SettableConfig {
	return vis.SettableConfig{
		CommandChannel:   command,
		OnClickDelay:     onClickDelay,
		FillColor:        fixed(fill),
		StalenessTimeout: vis.MigrateStalenessTimeout(stalenessTimeout),
		StateChannel:     state,
	}
}
