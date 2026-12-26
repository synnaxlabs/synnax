// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2

import (
	"maps"
	"slices"
	"strconv"

	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/set"
)

// PortChannel is a channel that a port of a device writes into: the channel of an
// input, or the state channel of an output.
type PortChannel struct {
	// Field is the path of the map that holds the port, such as analog_input.channels.
	Field string
	// Port is the DAQmx name of the port or line, such as ai3 or port0/line2.
	Port string
	// Channel is the key of the channel.
	Channel channel.Key
	// Drop removes the channel from the port: an input leaves the device, and an output
	// keeps its command.
	Drop func()
}

// PortChannels returns the channels that the ports of d write into: the analog inputs,
// the temperature channel, the counters, the digital input lines, and then the states
// of the analog and digital outputs, each map in port number order. It skips absent
// channels.
func PortChannels(d *Device) []PortChannel {
	var out []PortChannel
	add := func(field, port string, ch channel.Key, drop func()) {
		if ch != 0 {
			out = append(
				out,
				PortChannel{Field: field, Port: port, Channel: ch, Drop: drop},
			)
		}
	}
	addInputs(d, add)
	addOutputStates(d, add)
	return out
}

type addPortChannel = func(field, port string, ch channel.Key, drop func())

func addInputs(d *Device, add addPortChannel) {
	ai := d.AnalogInput.Channels
	for _, p := range sortedKeys(ai) {
		add("analog_input.channels", "ai"+itoa(p), ai[p], func() { delete(ai, p) })
	}
	if t := d.AnalogInput.Temperature; t != nil {
		add("analog_input.temperature", "temperature", *t, func() {
			d.AnalogInput.Temperature = nil
		})
	}
	for _, p := range sortedKeys(d.CounterInput) {
		if ch := d.CounterInput[p].Channel; ch != nil {
			add(
				"counter_input",
				"ctr"+itoa(p),
				*ch,
				func() { delete(d.CounterInput, p) },
			)
		}
	}
	for _, p := range sortedKeys(d.DigitalInput) {
		lines := d.DigitalInput[p].Lines
		for _, l := range sortedKeys(lines) {
			add("digital_input", lineName(p, l), lines[l], func() {
				delete(lines, l)
				if len(lines) == 0 {
					delete(d.DigitalInput, p)
				}
			})
		}
	}
}

func addOutputStates(d *Device, add addPortChannel) {
	for _, p := range sortedKeys(d.AnalogOutput) {
		if s := d.AnalogOutput[p].State; s != nil {
			add("analog_output", "ao"+itoa(p), *s, func() {
				out := d.AnalogOutput[p]
				out.State = nil
				d.AnalogOutput[p] = out
			})
		}
	}
	for _, p := range sortedKeys(d.DigitalOutput) {
		lines := d.DigitalOutput[p].Lines
		for _, l := range sortedKeys(lines) {
			if s := lines[l].State; s != nil {
				add("digital_output", lineName(p, l), *s, func() {
					pair := lines[l]
					pair.State = nil
					lines[l] = pair
				})
			}
		}
	}
}

// DropRepeats keeps the first port of each channel that several ports of d write into,
// in the order of PortChannels, and removes the channel from the others. A 0.62 Core
// does not refuse such a device. It returns the ports it removed the channel from.
func DropRepeats(d *Device) []PortChannel {
	held := set.New[channel.Key]()
	var dropped []PortChannel
	for _, pc := range PortChannels(d) {
		if held.Contains(pc.Channel) {
			pc.Drop()
			dropped = append(dropped, pc)
			continue
		}
		held.Add(pc.Channel)
	}
	return dropped
}

func sortedKeys[K uint8 | uint16, V any](m map[K]V) []K {
	return slices.Sorted(maps.Keys(m))
}

func itoa[K uint8 | uint16](n K) string { return strconv.Itoa(int(n)) }

func lineName(port uint16, line uint8) string {
	return "port" + itoa(port) + "/line" + itoa(line)
}
