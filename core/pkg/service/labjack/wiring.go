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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// place names a port, and what the device does there, by the path of its channel in the
// file of the device.
func place(kind, port string) string { return "ports." + kind + "." + port }

func addInputs[P ~string](places wiring.Places, kind string, ports map[P]channel.Key) {
	for port, ch := range ports {
		places.Add(place(kind, string(port)), ch)
	}
}

func addOutputs[P ~string](
	places wiring.Places,
	kind string,
	ports map[P]channel.CommandStatePair,
) {
	for port, pair := range ports {
		at := place(kind, string(port))
		places.AddOptional(at+".command", pair.Command)
		places.AddOptional(at+".state", pair.State)
	}
}

// places returns a wiring.Reader of the LabJack devices that devices holds.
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
		switch p := d.Ports.Variant.(type) {
		case device.T4Ports:
			addInputs(places, "analog_input", p.AnalogInput)
			addInputs(places, "digital_input", p.DigitalInput)
			addOutputs(places, "analog_output", p.AnalogOutput)
			addOutputs(places, "digital_output", p.DigitalOutput)
		case device.T7Ports:
			addInputs(places, "analog_input", p.AnalogInput)
			addInputs(places, "digital_input", p.DigitalInput)
			addOutputs(places, "analog_output", p.AnalogOutput)
			addOutputs(places, "digital_output", p.DigitalOutput)
		case device.T8Ports:
			addInputs(places, "analog_input", p.AnalogInput)
			addInputs(places, "digital_input", p.DigitalInput)
			addOutputs(places, "analog_output", p.AnalogOutput)
			addOutputs(places, "digital_output", p.DigitalOutput)
		}
		return places, nil
	}
}

func readSlots(c *ReadConfig) []wiring.Slot {
	dev := config.DeviceID(c.Device, device.ResourceID)
	slots := make([]wiring.Slot, 0, len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		kind := "analog_input"
		switch ch.Variant.(type) {
		case nil:
			continue
		case DigitalReadChannel:
			kind = "digital_input"
		}
		base := ch.Base()
		slots = append(slots, wiring.Slot{
			Device:  dev,
			Place:   place(kind, base.Port),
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

func writeSlots(c *WriteConfig) []wiring.Slot {
	dev := config.DeviceID(c.Device, device.ResourceID)
	slots := make([]wiring.Slot, 0, 2*len(c.Channels))
	for i := range c.Channels {
		ch := &c.Channels[i]
		kind := "analog_output"
		switch ch.Variant.(type) {
		case nil:
			continue
		case DigitalWriteChannel:
			kind = "digital_output"
		}
		base := ch.Base()
		at := place(kind, base.Port)
		slots = append(slots, wiring.Slot{
			Device:  dev,
			Place:   at + ".command",
			Path:    wiring.EntryPath(i, "cmd_channel"),
			Channel: base.CmdChannel,
			Set: func(key channel.Key) {
				base := ch.Base()
				base.CmdChannel = key
				ch.SetBase(base)
			},
		}, wiring.Slot{
			Device:  dev,
			Place:   at + ".state",
			Path:    wiring.EntryPath(i, "state_channel"),
			Channel: base.StateChannel,
			Set: func(key channel.Key) {
				base := ch.Base()
				base.StateChannel = key
				ch.SetBase(base)
			},
		})
	}
	return slots
}
