// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package labjack

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	v4 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/content"
)

// ScaleMigration returns the migration that moves the scales that a read config held
// before scales were records into records.
func (s *Service) ScaleMigration(names config.TaskNames) gorp.Migration {
	return config.StagedMigration(
		"v63_labjack_read_scales",
		v4.StagedScalesKVPrefix,
		names,
		func(
			ctx context.Context,
			tx gorp.Tx,
			ins alamos.Instrumentation,
			task string,
			cfg *ReadConfig,
			staged scale.InlineList,
		) error {
			cfg.Inline = &staged
			create, err := s.liftScales(ctx, tx, ins, task, cfg)
			if err != nil || create == nil {
				return err
			}
			return create(ctx, tx)
		},
	)
}

// liftScales points the channels of c at a new record for each of its inline scales,
// and clears them. task is the name of the task of c. It returns the write that creates
// the records, or nil when there are none.
func (s *Service) liftScales(
	ctx context.Context,
	snap gorp.Snapshot,
	ins alamos.Instrumentation,
	task string,
	c *ReadConfig,
) (func(context.Context, gorp.Tx) error, error) {
	list := c.Inline
	c.Inline = nil
	return s.scales.LiftInline(ctx, snap, ins, s.channels, task, list, inlineInputs(c))
}

// inlineInputs returns the channels of c that can take a scale.
func inlineInputs(c *ReadConfig) []scale.InlineInput {
	inputs := make([]scale.InlineInput, 0, len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		switch v := ch.Variant.(type) {
		case AnalogReadChannel:
			inputs = append(inputs, scale.InlineInput{
				Key:     v.Key,
				Channel: v.Channel,
				Unit:    analogUnit,
				Use:     func(key scale.Key) { v.Scale = &key; ch.Variant = v },
				Disable: func() { v.Disabled = true; ch.Variant = v },
			})
		case ThermocoupleReadChannel:
			inputs = append(inputs, scale.InlineInput{
				Key:     v.Key,
				Channel: v.Channel,
				Unit:    temperatureUnit(v.Units),
				Use:     func(key scale.Key) { v.Scale = &key; ch.Variant = v },
				Disable: func() { v.Disabled = true; ch.Variant = v },
			})
		case DigitalReadChannel:
		}
	}
	return inputs
}

// scaledInputs returns the enabled channels of c that use a scale.
func scaledInputs(c *ReadConfig) []scale.Input {
	var inputs []scale.Input
	for _, ch := range c.Channels {
		switch v := ch.Variant.(type) {
		case AnalogReadChannel:
			if v.Scale != nil && !v.Disabled {
				inputs = append(inputs, scale.Input{
					Name: "port " + v.Port, Unit: analogUnit, Scale: *v.Scale,
				})
			}
		case ThermocoupleReadChannel:
			if v.Scale != nil && !v.Disabled {
				inputs = append(inputs, scale.Input{
					Name:  "port " + v.Port,
					Unit:  temperatureUnit(v.Units),
					Scale: *v.Scale,
				})
			}
		case DigitalReadChannel:
		}
	}
	return inputs
}

// scaledOutputs returns the enabled channels of c that use a scale.
func scaledOutputs(c *WriteConfig) []scale.Input {
	return lo.FilterMap(c.Channels, func(ch WriteChannel, _ int) (scale.Input, bool) {
		v, ok := ch.Variant.(AnalogWriteChannel)
		if !ok || v.Scale == nil || v.Disabled {
			return scale.Input{}, false
		}
		return scale.Input{
			Name:  "port " + v.Port,
			Unit:  analogUnit,
			Scale: *v.Scale,
		}, true
	})
}

// hashScales returns the config.ServiceConfig.HashReferences of a config of type C. It
// writes the curve of each scale of an enabled channel. scaledOf returns the enabled
// channels of a config that use a scale.
func (s *Service) hashScales[C any](
	scaledOf func(*C) []scale.Input,
) func(context.Context, gorp.Snapshot, *C, *content.Hash) error {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		c *C,
		h *content.Hash,
	) error {
		return s.scales.Hash(ctx, snap, h, lo.Map(
			scaledOf(c), func(in scale.Input, _ int) scale.Key { return in.Scale },
		)...)
	}
}

// checkScales returns the config.ServiceConfig.CheckReferences of a config of type C.
// It fails when the port of an enabled channel is in another unit than its scale takes.
// scaledOf returns the enabled channels of a config that use a scale.
func (s *Service) checkScales[C any](
	scaledOf func(*C) []scale.Input,
) func(context.Context, gorp.Snapshot, *C) error {
	return func(ctx context.Context, snap gorp.Snapshot, c *C) error {
		return s.scales.CheckUnits(ctx, snap, scaledOf(c))
	}
}

// analogUnit is the unit of the port of an analog channel.
const analogUnit = "V"

// temperatureUnit returns the name of the unit that a thermocouple reads in, or an
// empty name for units that the validation of the config refuses.
func temperatureUnit(u TemperatureUnits) string {
	switch u {
	case TemperatureUnitsCelsius:
		return "°C"
	case TemperatureUnitsFahrenheit:
		return "°F"
	case TemperatureUnitsKelvin:
		return "K"
	default:
		return ""
	}
}
