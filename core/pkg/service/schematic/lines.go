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
	active := symbol.BuiltinActive(enumeration.SwitchKey)
	rate := symbol.BuiltinNumber("rate", "Rate")
	line := func(kind EdgeConfigType, states ...symbol.State) symbol.Builtin {
		return symbol.Builtin{
			Name:     string(kind),
			States:   states,
			Commands: []symbol.Command{},
		}
	}
	return []symbol.Builtin{
		line(PipeEdgeConfigType, active, rate, contents),
		line(JacketedEdgeConfigType, active, rate, contents),
		line(HoseEdgeConfigType, active, rate, contents),
		line(HydraulicEdgeConfigType, active, rate, contents),
		line(PneumaticEdgeConfigType, active, rate, contents),
		line(CapillaryEdgeConfigType, contents),
		line(ElectricEdgeConfigType, rate),
		line(ConnectionEdgeConfigType, rate),
		line(VacuumEdgeConfigType, rate),
		line(PowerEdgeConfigType, rate),
		line(DataEdgeConfigType, symbol.BuiltinNumber("messages", "Messages")),
	}
}

func overridesLineEnumeration(b StateBinding) bool {
	return (b.Key == "contents" || b.Key == "active") &&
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
