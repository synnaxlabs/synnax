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
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	legacy "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/types"
)

// configsBeforeFill brings the stored configs of each data task to the shape that
// fillFromPorts reads. The config tables skip these migrations when they open.
func configsBeforeFill() map[string][]gorp.Migration {
	return map[string][]gorp.Migration{
		types.Name[AnalogReadConfig]():   {v3.AnalogReadMigration},
		types.Name[AnalogWriteConfig]():  {v3.AnalogWriteMigration},
		types.Name[CounterReadConfig]():  {v3.CounterReadMigration},
		types.Name[DigitalReadConfig]():  {v3.DigitalReadMigration},
		types.Name[DigitalWriteConfig](): {v3.DigitalWriteMigration},
	}
}

// portFiller gives the entries of the stored tasks the channels that the port maps of
// their devices hold.
type portFiller struct {
	config.Filler
	devices map[legacy.Key]legacyProperties
}

// fillFromPorts gives each entry of a stored NI task that holds no channel the one that
// the port map of its device holds at its port. It keeps every channel that an entry
// holds. It leaves an entry with no channel when the channel of the map does not exist
// or does not fit the port, and when an enabled entry of the task uses it.
func fillFromPorts(
	ctx context.Context,
	tx gorp.Tx,
	channels *channel.Service,
	devices []legacy.Device,
) error {
	f := portFiller{devices: make(map[legacy.Key]legacyProperties, len(devices))}
	keys := make(set.Set[channel.Key])
	for _, d := range devices {
		var p legacyProperties
		if err := legacy.Decode(d, &p); err != nil {
			// The cutover drops the device and reports it.
			continue
		}
		f.devices[d.Key] = p
		for _, in := range []legacyInputs{p.AnalogInput, p.CounterInput, p.DigitalInput} {
			keys.Add(slices.Collect(maps.Values(in.Channels))...)
		}
		for _, out := range []legacyPairs{p.AnalogOutput, p.DigitalOutput} {
			for _, pair := range out.Channels {
				keys.Add(pair.Command, pair.State)
			}
		}
	}
	var err error
	if f.Filler, err = config.NewFiller(ctx, tx, channels, keys); err != nil {
		return err
	}
	if err = config.RewriteStored(ctx, tx, f.fillAnalogRead); err != nil {
		return err
	}
	if err = config.RewriteStored(ctx, tx, f.fillAnalogWrite); err != nil {
		return err
	}
	if err = config.RewriteStored(ctx, tx, f.fillCounterRead); err != nil {
		return err
	}
	if err = config.RewriteStored(ctx, tx, f.fillDigitalRead); err != nil {
		return err
	}
	return config.RewriteStored(ctx, tx, f.fillDigitalWrite)
}

func legacyLine(port uint32, line uint8) string {
	return fmt.Sprintf("%dl%d", port, line)
}

// disableReplaced calls taskversions.DisableReplaced for the stored write tasks. An
// analog output that generates its own signal has no command.
func disableReplaced(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
) error {
	if err := taskversions.DisableReplaced(
		ctx, tx, ins,
		func(c *v3.AnalogWriteConfig) []taskversions.Output {
			outputs := make([]taskversions.Output, len(c.Channels))
			for i, ch := range c.Channels {
				if ch.Variant == nil {
					continue
				}
				if _, base, out := commandedFields(ch.Variant); out != nil {
					outputs[i] = taskversions.Output{
						Name:     fmt.Sprintf("ao%d", base.Port),
						Command:  out.CmdChannel,
						Disabled: base.Disabled,
					}
				}
			}
			return outputs
		},
		func(c *v3.AnalogWriteConfig, i int) {
			v, base, _ := commandedFields(c.Channels[i].Variant)
			base.Disabled = true
			if variant, ok := reflect.TypeAssert[v3.AOChannelVariant](v); ok {
				c.Channels[i].Variant = variant
			}
		},
	); err != nil {
		return err
	}
	return taskversions.DisableReplaced(
		ctx, tx, ins,
		func(c *v3.DigitalWriteConfig) []taskversions.Output {
			outputs := make([]taskversions.Output, len(c.Channels))
			for i, ch := range c.Channels {
				outputs[i] = taskversions.Output{
					Name:     fmt.Sprintf("port%d/line%d", ch.Port, ch.Line),
					Command:  ch.CmdChannel,
					Disabled: ch.Disabled,
				}
			}
			return outputs
		},
		func(c *v3.DigitalWriteConfig, i int) { c.Channels[i].Disabled = true },
	)
}

// analogOutputsOf returns the outputs of c. One that generates its own signal has no
// command.
func analogOutputsOf(c *AnalogWriteConfig) []taskversions.Output {
	outputs := make([]taskversions.Output, len(c.Channels))
	for i, ch := range c.Channels {
		if commanded, ok := commandedOf(ch); ok {
			base := ch.Base()
			outputs[i] = taskversions.Output{
				Name:     fmt.Sprintf("ao%d", base.Port),
				Command:  commanded.CmdChannel,
				Disabled: base.Disabled,
			}
		}
	}
	return outputs
}

func disableAnalogOutput(c *AnalogWriteConfig, i int) {
	base := c.Channels[i].Base()
	base.Disabled = true
	c.Channels[i].SetBase(base)
}

func digitalOutputsOf(c *DigitalWriteConfig) []taskversions.Output {
	outputs := make([]taskversions.Output, len(c.Channels))
	for i, ch := range c.Channels {
		outputs[i] = taskversions.Output{
			Name:     lineAddress(ch.Port, ch.Line),
			Command:  ch.CmdChannel,
			Disabled: ch.Disabled,
		}
	}
	return outputs
}

// fieldsOf returns a copy of the struct in variant whose fields can be set.
func fieldsOf(variant any) reflect.Value {
	v := reflect.New(reflect.TypeOf(variant)).Elem()
	v.Set(reflect.ValueOf(variant))
	return v
}

// fieldOf returns the address of the field of v with the given name.
func fieldOf[F any](v reflect.Value, name string) *F {
	field, ok := reflect.TypeAssert[*F](v.FieldByName(name).Addr())
	if !ok {
		panic(fmt.Sprintf("%s of %s has another type", name, v.Type()))
	}
	return field
}

func (f portFiller) fillAnalogRead(c *v3.AnalogReadConfig) bool {
	used := make(set.Set[channel.Key])
	variants := make([]reflect.Value, len(c.Channels))
	for i, ch := range c.Channels {
		if ch.Variant == nil {
			continue
		}
		variants[i] = fieldsOf(ch.Variant)
		if !*fieldOf[bool](variants[i], "Disabled") {
			used.Add(*fieldOf[channel.Key](variants[i], "Channel"))
		}
	}
	filled := false
	for i, v := range variants {
		if !v.IsValid() {
			continue
		}
		port := legacyTemperatureKey
		if _, ok := c.Channels[i].Variant.(v3.AITempBuiltinChannel); !ok {
			port = strconv.FormatUint(uint64(*fieldOf[uint32](v, "Port")), 10)
		}
		ports := f.devices[*fieldOf[legacy.Key](v, "Device")].AnalogInput
		if f.Take(
			fieldOf[channel.Key](v, "Channel"),
			ports.Channels[port],
			config.AnalogTypes(),
			*fieldOf[bool](v, "Disabled"),
			used,
		) {
			if variant, ok := reflect.TypeAssert[v3.AIChannelVariant](v); ok {
				c.Channels[i].Variant = variant
				filled = true
			}
		}
	}
	return filled
}

func (f portFiller) fillCounterRead(c *v3.CounterReadConfig) bool {
	used := make(set.Set[channel.Key])
	for _, ch := range c.Channels {
		if base := ch.Base(); !base.Disabled {
			used.Add(base.Channel)
		}
	}
	filled := false
	for i, ch := range c.Channels {
		if ch.Variant == nil {
			continue
		}
		base := ch.Base()
		key := f.devices[base.Device].CounterInput.
			Channels[strconv.FormatUint(uint64(base.Port), 10)]
		if f.Take(&base.Channel, key, config.AnalogTypes(), base.Disabled, used) {
			c.Channels[i].SetBase(base)
			filled = true
		}
	}
	return filled
}

func (f portFiller) fillDigitalRead(c *v3.DigitalReadConfig) bool {
	ports := f.devices[c.Device].DigitalInput.Channels
	used := make(set.Set[channel.Key])
	for _, ch := range c.Channels {
		if !ch.Disabled {
			used.Add(ch.Channel)
		}
	}
	filled := false
	for i := range c.Channels {
		ch := &c.Channels[i]
		key := ports[legacyLine(ch.Port, ch.Line)]
		if f.Take(&ch.Channel, key, config.DigitalTypes(), ch.Disabled, used) {
			filled = true
		}
	}
	return filled
}

// commandedFields returns the fields of variant that all outputs have and the ones that
// only an output with a command has. It returns nil for the second when the output
// generates its own signal.
func commandedFields(
	variant v3.AOChannelVariant,
) (reflect.Value, *v3.BaseAOChannel, *v3.CommandedAOChannel) {
	v := fieldsOf(variant)
	base := fieldOf[v3.BaseAOChannel](v, "BaseAOChannel")
	if _, ok := variant.(v3.AOFuncGenChannel); ok {
		return v, base, nil
	}
	return v, base, fieldOf[v3.CommandedAOChannel](v, "CommandedAOChannel")
}

func (f portFiller) fillAnalogWrite(c *v3.AnalogWriteConfig) bool {
	ports := f.devices[c.Device].AnalogOutput.Channels
	used := make(set.Set[channel.Key])
	for _, ch := range c.Channels {
		if ch.Variant == nil {
			continue
		}
		_, base, out := commandedFields(ch.Variant)
		if out != nil && !base.Disabled {
			used.Add(out.CmdChannel, out.StateChannel)
		}
	}
	filled := false
	for i, ch := range c.Channels {
		if ch.Variant == nil {
			continue
		}
		v, base, out := commandedFields(ch.Variant)
		if out == nil {
			continue
		}
		pair := ports[strconv.FormatUint(uint64(base.Port), 10)]
		if f.TakeOutput(
			&out.CmdChannel, &out.StateChannel, pair.Command, pair.State,
			config.AnalogTypes(), base.Disabled, used,
		) {
			if variant, ok := reflect.TypeAssert[v3.AOChannelVariant](v); ok {
				c.Channels[i].Variant = variant
				filled = true
			}
		}
	}
	return filled
}

func (f portFiller) fillDigitalWrite(c *v3.DigitalWriteConfig) bool {
	ports := f.devices[c.Device].DigitalOutput.Channels
	used := make(set.Set[channel.Key])
	for _, ch := range c.Channels {
		if !ch.Disabled {
			used.Add(ch.CmdChannel, ch.StateChannel)
		}
	}
	filled := false
	for i := range c.Channels {
		ch := &c.Channels[i]
		pair := ports[legacyLine(ch.Port, ch.Line)]
		if f.TakeOutput(
			&ch.CmdChannel, &ch.StateChannel, pair.Command, pair.State,
			config.SwitchTypes(), ch.Disabled, used,
		) {
			filled = true
		}
	}
	return filled
}
