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
	"reflect"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
)

// Each place is the path of its channel in the file of the device.

const temperaturePlace = "analog_input.temperature"

func portPlace(kind string, port uint16, field string) string {
	return fmt.Sprintf("%s.%d.%s", kind, port, field)
}

func analogInputPlace(port uint16) string {
	return fmt.Sprintf("analog_input.channels.%d", port)
}

func inputLinePlace(port uint16, line uint8) string {
	return portPlace("digital_input", port, fmt.Sprintf("lines.%d", line))
}

func outputLinePlace(port uint16, line uint8, field string) string {
	return portPlace("digital_output", port, fmt.Sprintf("lines.%d.%s", line, field))
}

// places returns a wiring.Reader of the NI devices that devices holds.
func places(devices *device.Service) wiring.Reader {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		key device.Key,
	) (wiring.Places, error) {
		var d device.Device
		if err := devices.NewRetrieve().
			Where(device.MatchKeys(key)).
			Entry(&d).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		places := make(wiring.Places)
		places.AddOptional(temperaturePlace, d.AnalogInput.Temperature)
		for port, ch := range d.AnalogInput.Channels {
			places.Add(analogInputPlace(port), ch)
		}
		for port, chs := range d.CounterInput {
			places.AddOptional(portPlace("counter_input", port, "channel"), chs.Channel)
		}
		for port, chs := range d.DigitalInput {
			for line, ch := range chs.Lines {
				places.Add(inputLinePlace(port, line), ch)
			}
		}
		for port, chs := range d.AnalogOutput {
			places.AddOptional(portPlace("analog_output", port, "command"), chs.Command)
			places.AddOptional(portPlace("analog_output", port, "state"), chs.State)
		}
		for port, chs := range d.DigitalOutput {
			for line, pair := range chs.Lines {
				places.AddOptional(outputLinePlace(port, line, "command"), pair.Command)
				places.AddOptional(outputLinePlace(port, line, "state"), pair.State)
			}
		}
		return places, nil
	}
}

// setAIChannel puts key in the channel field of ch, which every variant has.
func setAIChannel(ch *AIChannel, key channel.Key) {
	v := reflect.New(reflect.TypeOf(ch.Variant)).Elem()
	v.Set(reflect.ValueOf(ch.Variant))
	v.FieldByName("Channel").Set(reflect.ValueOf(key))
	reflect.ValueOf(&ch.Variant).Elem().Set(v)
}

func analogReadSlots(c *AnalogReadConfig) []wiring.Slot {
	slots := make([]wiring.Slot, 0, len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		var at string
		switch ch.Variant.(type) {
		case nil:
			continue
		case AITempBuiltinChannel:
			at = temperaturePlace
		default:
			at = analogInputPlace(aiField[uint16](*ch, "Port"))
		}
		slots = append(slots, wiring.Slot{
			Device:  deviceID(aiDevice(*ch)),
			Place:   at,
			Path:    wiring.EntryPath(i, "channel"),
			Channel: aiField[channel.Key](*ch, "Channel"),
			Set:     func(key channel.Key) { setAIChannel(ch, key) },
		})
	}
	return slots
}

func counterReadSlots(c *CounterReadConfig) []wiring.Slot {
	slots := make([]wiring.Slot, 0, len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		if ch.Variant == nil {
			continue
		}
		base := ch.Base()
		slots = append(slots, wiring.Slot{
			Device:  deviceID(base.Device),
			Place:   portPlace("counter_input", base.Port, "channel"),
			Path:    wiring.EntryPath(i, "channel"),
			Channel: base.Channel,
			Set: func(key channel.Key) {
				base := ch.Base()
				base.Channel = key
				ch.SetBase(base)
			},
		})
	}
	return slots
}

func digitalReadSlots(c *DigitalReadConfig) []wiring.Slot {
	slots := make([]wiring.Slot, len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		slots[i] = wiring.Slot{
			Device:  deviceID(ch.Device),
			Place:   inputLinePlace(ch.Port, ch.Line),
			Path:    wiring.EntryPath(i, "channel"),
			Channel: ch.Channel,
			Set:     func(key channel.Key) { ch.Channel = key },
		}
	}
	return slots
}

// setCommanded applies change to the output channels of ch.
func setCommanded(ch *AOChannel, change func(*CommandedAOChannel)) {
	switch v := ch.Variant.(type) {
	case AOCurrentChannel:
		change(&v.CommandedAOChannel)
		ch.Variant = v
	case AOVoltageChannel:
		change(&v.CommandedAOChannel)
		ch.Variant = v
	}
}

// analogWriteSlots leaves out a function generator, which takes no command.
func analogWriteSlots(c *AnalogWriteConfig) []wiring.Slot {
	slots := make([]wiring.Slot, 0, 2*len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		var commanded *CommandedAOChannel
		setCommanded(ch, func(c *CommandedAOChannel) { commanded = c })
		if commanded == nil {
			continue
		}
		base := ch.Base()
		slots = append(slots, wiring.Slot{
			Device:  deviceID(base.Device),
			Place:   portPlace("analog_output", base.Port, "command"),
			Path:    wiring.EntryPath(i, "cmd_channel"),
			Channel: commanded.CmdChannel,
			Set: func(key channel.Key) {
				setCommanded(ch, func(c *CommandedAOChannel) { c.CmdChannel = key })
			},
		}, wiring.Slot{
			Device:  deviceID(base.Device),
			Place:   portPlace("analog_output", base.Port, "state"),
			Path:    wiring.EntryPath(i, "state_channel"),
			Channel: commanded.StateChannel,
			Set: func(key channel.Key) {
				setCommanded(ch, func(c *CommandedAOChannel) { c.StateChannel = key })
			},
		})
	}
	return slots
}

func digitalWriteSlots(c *DigitalWriteConfig) []wiring.Slot {
	slots := make([]wiring.Slot, 0, 2*len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		slots = append(slots, wiring.Slot{
			Device:  deviceID(ch.Device),
			Place:   outputLinePlace(ch.Port, ch.Line, "command"),
			Path:    wiring.EntryPath(i, "cmd_channel"),
			Channel: ch.CmdChannel,
			Set:     func(key channel.Key) { ch.CmdChannel = key },
		}, wiring.Slot{
			Device:  deviceID(ch.Device),
			Place:   outputLinePlace(ch.Port, ch.Line, "state"),
			Path:    wiring.EntryPath(i, "state_channel"),
			Channel: ch.StateChannel,
			Set:     func(key channel.Key) { ch.StateChannel = key },
		})
	}
	return slots
}
