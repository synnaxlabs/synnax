// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic

import (
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
)

// Lines returns the line kinds that the Core ships and the states they read.
func Lines() []symbol.Builtin {
	contents := symbol.State{Variant: symbol.EnumerationState{
		BaseState:   symbol.BaseState{Key: "contents", Name: "Contents"},
		Enumeration: new(enumeration.LineContentsKey),
		Match:       symbol.Matcher{Variant: symbol.ExactMatcher{}},
		Default:     2,
	}}
	flow := symbol.BuiltinNumber("flow", "Flow")
	line := func(kind EdgeConfigType, states ...symbol.State) symbol.Builtin {
		return symbol.Builtin{
			Name:     string(kind),
			States:   states,
			Commands: []symbol.Command{},
		}
	}
	return []symbol.Builtin{
		line(PipeEdgeConfigType, flow, contents),
		line(JacketedEdgeConfigType, flow, contents),
		line(HoseEdgeConfigType, flow, contents),
		line(HydraulicEdgeConfigType, flow, contents),
		line(PneumaticEdgeConfigType, flow, contents),
		line(CapillaryEdgeConfigType, contents),
		line(ElectricEdgeConfigType, flow),
		line(ConnectionEdgeConfigType, flow),
		line(VacuumEdgeConfigType, flow),
		line(PowerEdgeConfigType, flow),
		line(DataEdgeConfigType, symbol.BuiltinNumber("messages", "Messages")),
	}
}

func overridesLineEnumeration(b StateBinding) bool {
	return b.Key == "contents" &&
		(b.Enumeration != nil || b.Match != nil || b.Default != nil)
}

func lineCommand(b StateBinding) (ChannelSource, bool) {
	if b.Source == nil {
		return ChannelSource{}, false
	}
	src, ok := b.Source.Variant.(ChannelSource)
	return src, ok && src.Command != nil
}

func lineBindings(cfg EdgeConfig) (EdgeConfigType, []StateBinding) {
	switch v := cfg.Variant.(type) {
	case PipeEdgeConfig:
		return PipeEdgeConfigType, v.States
	case JacketedEdgeConfig:
		return JacketedEdgeConfigType, v.States
	case HoseEdgeConfig:
		return HoseEdgeConfigType, v.States
	case HydraulicEdgeConfig:
		return HydraulicEdgeConfigType, v.States
	case PneumaticEdgeConfig:
		return PneumaticEdgeConfigType, v.States
	case CapillaryEdgeConfig:
		return CapillaryEdgeConfigType, v.States
	case ElectricEdgeConfig:
		return ElectricEdgeConfigType, v.States
	case ConnectionEdgeConfig:
		return ConnectionEdgeConfigType, v.States
	case VacuumEdgeConfig:
		return VacuumEdgeConfigType, v.States
	case PowerEdgeConfig:
		return PowerEdgeConfigType, v.States
	case DataEdgeConfig:
		return DataEdgeConfigType, v.States
	}
	return "", nil
}
