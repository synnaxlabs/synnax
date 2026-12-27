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
	"github.com/synnaxlabs/x/errors"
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

// hashRead writes to h what each scale of an enabled channel of c does to a reading.
func (s *Service) hashRead(
	ctx context.Context,
	snap gorp.Snapshot,
	c *ReadConfig,
	h *content.Hash,
) error {
	return s.scales.Hash(ctx, snap, h, lo.Map(
		scaledInputs(c), func(in scale.Input, _ int) scale.Key { return in.Scale },
	)...)
}

// checkReadStart returns a validation error when an enabled channel of c reads in
// another unit than its scale takes.
func (s *Service) checkReadStart(
	ctx context.Context,
	snap gorp.Snapshot,
	c *ReadConfig,
) error {
	return s.scales.CheckUnits(ctx, snap, scaledInputs(c))
}

// analogUnit is the unit that an analog channel reads in.
const analogUnit = "V"

// temperatureUnit returns the name of the unit that a thermocouple reads in.
func temperatureUnit(u TemperatureUnits) string {
	switch u {
	case TemperatureUnitsCelsius:
		return "°C"
	case TemperatureUnitsFahrenheit:
		return "°F"
	case TemperatureUnitsKelvin:
		return "K"
	default:
		panic(errors.Newf("labjack: unknown temperature units %q", u))
	}
}
