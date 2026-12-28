// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ni

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	v4 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/errors"
)

// AnalogScaleMigration returns the migration that moves the scales that an analog read
// config held before scales were records into records.
func (s *Service) AnalogScaleMigration(names config.TaskNames) gorp.Migration {
	return s.scaleMigration(
		"v63_ni_analog_read_scales",
		v4.StagedAnalogScalesKVPrefix,
		names,
		analogInputs,
	)
}

// CounterScaleMigration returns the migration that moves the scales that a counter read
// config held before scales were records into records.
func (s *Service) CounterScaleMigration(names config.TaskNames) gorp.Migration {
	return s.scaleMigration(
		"v63_ni_counter_read_scales",
		v4.StagedCounterScalesKVPrefix,
		names,
		counterInputs,
	)
}

// OutputScaleMigration returns the migration that moves the scales that an analog write
// config held before scales were records into records.
func (s *Service) OutputScaleMigration(names config.TaskNames) gorp.Migration {
	return s.scaleMigration(
		"v63_ni_analog_write_scales",
		v4.StagedOutputScalesKVPrefix,
		names,
		analogOutputs,
	)
}

func (s *Service) scaleMigration[C gorp.Entry[uuid.UUID]](
	name string,
	prefix string,
	names config.TaskNames,
	inputsOf func(C) []scale.InlineInput,
) gorp.Migration {
	return config.StagedMigration(name, prefix, names, func(
		ctx context.Context,
		tx gorp.Tx,
		ins alamos.Instrumentation,
		task string,
		cfg C,
		staged scale.InlineList,
	) error {
		create, err := s.liftScales(ctx, tx, ins, task, &staged, inputsOf(cfg))
		if err != nil || create == nil {
			return err
		}
		return create(ctx, tx)
	})
}

// liftScales points each input of inputs that list scales at a new record. task is the
// name of the task of the inputs. It returns the write that creates the records, or nil
// when there are none.
func (s *Service) liftScales(
	ctx context.Context,
	snap gorp.Snapshot,
	ins alamos.Instrumentation,
	task string,
	list *scale.InlineList,
	inputs []scale.InlineInput,
) (func(context.Context, gorp.Tx) error, error) {
	if list == nil {
		return nil, nil
	}
	return s.scales.LiftInline(ctx, snap, ins, s.channels, task, &scale.InlineList{
		Scales: lo.Map(list.Scales, func(in scale.Inline, _ int) scale.Inline {
			in.InputUnit = unitSymbol(in.InputUnit)
			in.OutputUnit = unitSymbol(in.OutputUnit)
			return in
		}),
	}, inputs)
}

// analogInputs returns the channels of c in the form that takes a new scale record.
func analogInputs(c *AnalogReadConfig) []scale.InlineInput {
	inputs := make([]scale.InlineInput, 0, len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		if ch.Variant == nil {
			continue
		}
		inputs = append(inputs, scale.InlineInput{
			Key:     aiField[string](*ch, "Key"),
			Channel: aiField[channel.Key](*ch, "Channel"),
			Unit:    portUnit(ch.Variant),
			Use:     func(key scale.Key) { setAIField(ch, "Scale", &key) },
			Disable: func() { setAIField(ch, "Disabled", true) },
		})
	}
	return inputs
}

// counterInputs returns the channels of c in the form that takes a new scale record.
func counterInputs(c *CounterReadConfig) []scale.InlineInput {
	inputs := make([]scale.InlineInput, 0, len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		if ch.Variant == nil {
			continue
		}
		base := ch.Base()
		inputs = append(inputs, scale.InlineInput{
			Key:     base.Key,
			Channel: base.Channel,
			Unit:    portUnit(ch.Variant),
			Use:     func(key scale.Key) { base.Scale = &key; ch.SetBase(base) },
			Disable: func() { base.Disabled = true; ch.SetBase(base) },
		})
	}
	return inputs
}

// analogOutputs returns the channels of c that take commands in the form that takes a
// new scale record.
func analogOutputs(c *AnalogWriteConfig) []scale.InlineInput {
	var outputs []scale.InlineInput
	for i := range c.Channels {
		ch := &c.Channels[i]
		commanded, ok := commandedOf(*ch)
		if !ok {
			continue
		}
		base := ch.Base()
		outputs = append(outputs, scale.InlineInput{
			Key:     base.Key,
			Channel: commanded.CmdChannel,
			Unit:    portUnit(ch.Variant),
			Use: func(key scale.Key) {
				commanded.Scale = &key
				setCommanded(ch, commanded)
			},
			Disable: func() { base.Disabled = true; ch.SetBase(base) },
		})
	}
	return outputs
}

// commandedOf returns the channels and the scale of the commands of ch, or false for an
// output that takes no commands.
func commandedOf(ch AOChannel) (CommandedAOChannel, bool) {
	switch v := ch.Variant.(type) {
	case AOCurrentChannel:
		return v.CommandedAOChannel, true
	case AOVoltageChannel:
		return v.CommandedAOChannel, true
	default:
		return CommandedAOChannel{}, false
	}
}

// setCommanded sets what commandedOf returns for ch.
func setCommanded(ch *AOChannel, commanded CommandedAOChannel) {
	switch v := ch.Variant.(type) {
	case AOCurrentChannel:
		v.CommandedAOChannel = commanded
		ch.Variant = v
	case AOVoltageChannel:
		v.CommandedAOChannel = commanded
		ch.Variant = v
	}
}

// setAIField sets the field of ch with the given name, as aiField reads it.
func setAIField[F any](ch *AIChannel, name string, value F) {
	v := reflect.New(reflect.TypeOf(ch.Variant)).Elem()
	v.Set(reflect.ValueOf(ch.Variant))
	v.FieldByName(name).Set(reflect.ValueOf(value))
	variant, ok := reflect.TypeAssert[v4.AIChannelVariant](v)
	if !ok {
		panic(errors.Newf("%T is not an analog input variant", v.Interface()))
	}
	ch.Variant = variant
}

// scaledAnalogInputs returns the enabled channels of c that use a scale.
func scaledAnalogInputs(c *AnalogReadConfig) []scale.Input {
	return lo.FilterMap(c.Channels, func(ch AIChannel, _ int) (scale.Input, bool) {
		key := aiField[*scale.Key](ch, "Scale")
		if key == nil || aiDisabled(ch) {
			return scale.Input{}, false
		}
		return scale.Input{
			Name:  cmp.Or(analogReadAddress(ch), "the built-in temperature sensor"),
			Unit:  portUnit(ch.Variant),
			Scale: *key,
		}, true
	})
}

// scaledCounterInputs returns the enabled channels of c that use a scale.
func scaledCounterInputs(c *CounterReadConfig) []scale.Input {
	return lo.FilterMap(c.Channels, func(ch CIChannel, _ int) (scale.Input, bool) {
		base := ch.Base()
		if base.Scale == nil || base.Disabled {
			return scale.Input{}, false
		}
		return scale.Input{
			Name:  fmt.Sprintf("ctr%d", base.Port),
			Unit:  portUnit(ch.Variant),
			Scale: *base.Scale,
		}, true
	})
}

// scaledAnalogOutputs returns the enabled channels of c that use a scale.
func scaledAnalogOutputs(c *AnalogWriteConfig) []scale.Input {
	return lo.FilterMap(c.Channels, func(ch AOChannel, _ int) (scale.Input, bool) {
		commanded, _ := commandedOf(ch)
		base := ch.Base()
		if commanded.Scale == nil || base.Disabled {
			return scale.Input{}, false
		}
		return scale.Input{
			Name:  fmt.Sprintf("ao%d", base.Port),
			Unit:  portUnit(ch.Variant),
			Scale: *commanded.Scale,
		}, true
	})
}

// hashScales returns the config.ServiceConfig.HashReferences of a config of type C. It
// writes what hashDevices writes, and then the curve of each scale of an enabled
// channel. scaledOf returns the enabled channels of a config that use a scale.
func (s *Service) hashScales[C any](
	hashDevices func(context.Context, gorp.Snapshot, *C, *content.Hash) error,
	scaledOf func(*C) []scale.Input,
) func(context.Context, gorp.Snapshot, *C, *content.Hash) error {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		c *C,
		h *content.Hash,
	) error {
		if err := hashDevices(ctx, snap, c, h); err != nil {
			return err
		}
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
