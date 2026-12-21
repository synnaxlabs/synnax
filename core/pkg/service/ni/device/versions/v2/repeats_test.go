// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v2"
)

func key(k channel.Key) *channel.Key { return new(k) }

// fullDevice holds one channel in every kind of port, with keys 1 to 7.
func fullDevice() v2.Device {
	return v2.Device{
		AnalogInput: v2.AnalogInputPorts{
			Temperature: key(2),
			Channels:    map[uint16]channel.Key{10: 1},
		},
		CounterInput: map[uint16]v2.CounterInputChannels{0: {Channel: key(3)}},
		DigitalInput: map[uint16]v2.DigitalInputChannels{
			1: {Lines: map[uint8]channel.Key{4: 4}},
		},
		AnalogOutput: map[uint16]v2.AnalogOutputChannels{
			2: {Command: key(9), State: key(5)},
		},
		DigitalOutput: map[uint16]v2.DigitalOutputChannels{
			0: {Lines: map[uint8]channel.CommandStatePair{
				7: {Command: 9, State: key(6)},
			}},
		},
	}
}

type portRef struct {
	Field   string
	Port    string
	Channel channel.Key
}

func refs(pcs []v2.PortChannel) []portRef {
	out := make([]portRef, len(pcs))
	for i, pc := range pcs {
		out[i] = portRef{Field: pc.Field, Port: pc.Port, Channel: pc.Channel}
	}
	return out
}

var _ = Describe("PortChannels", func() {
	It(
		"Should list the inputs, then the states, with the DAQmx name of each port",
		func() {
			d := fullDevice()
			Expect(refs(v2.PortChannels(&d))).To(Equal([]portRef{
				{Field: "analog_input.channels", Port: "ai10", Channel: 1},
				{Field: "analog_input.temperature", Port: "temperature", Channel: 2},
				{Field: "counter_input", Port: "ctr0", Channel: 3},
				{Field: "digital_input", Port: "port1/line4", Channel: 4},
				{Field: "analog_output", Port: "ao2", Channel: 5},
				{Field: "digital_output", Port: "port0/line7", Channel: 6},
			}))
		},
	)

	It("Should list each map in port number order", func() {
		d := v2.Device{AnalogInput: v2.AnalogInputPorts{
			Channels: map[uint16]channel.Key{10: 1, 2: 2, 1: 3},
		}}
		ports := make([]string, 0, 3)
		for _, pc := range v2.PortChannels(&d) {
			ports = append(ports, pc.Port)
		}
		Expect(ports).To(Equal([]string{"ai1", "ai2", "ai10"}))
	})

	It("Should skip absent channels and command channels", func() {
		d := v2.Device{
			AnalogInput:  v2.AnalogInputPorts{Channels: map[uint16]channel.Key{0: 0}},
			CounterInput: map[uint16]v2.CounterInputChannels{0: {}},
			AnalogOutput: map[uint16]v2.AnalogOutputChannels{0: {Command: key(1)}},
			DigitalOutput: map[uint16]v2.DigitalOutputChannels{
				0: {Lines: map[uint8]channel.CommandStatePair{0: {Command: 2}}},
			},
		}
		Expect(v2.PortChannels(&d)).To(BeEmpty())
	})
})

var _ = Describe("DropRepeats", func() {
	It("Should leave a device with no repeat as it was", func() {
		d := fullDevice()
		Expect(v2.DropRepeats(&d)).To(BeEmpty())
		Expect(d).To(Equal(fullDevice()))
	})

	It("Should keep the lower port number of a repeated input", func() {
		d := v2.Device{AnalogInput: v2.AnalogInputPorts{
			Channels: map[uint16]channel.Key{10: 1, 2: 1},
		}}
		Expect(refs(v2.DropRepeats(&d))).To(Equal([]portRef{
			{Field: "analog_input.channels", Port: "ai10", Channel: 1},
		}))
		Expect(d.AnalogInput.Channels).To(Equal(map[uint16]channel.Key{2: 1}))
	})

	It("Should keep the input of a channel that is also a state", func() {
		d := fullDevice()
		d.AnalogOutput[2] = v2.AnalogOutputChannels{Command: key(9), State: key(1)}
		d.DigitalOutput[0].Lines[7] = channel.CommandStatePair{
			Command: 9,
			State:   key(4),
		}
		Expect(refs(v2.DropRepeats(&d))).To(Equal([]portRef{
			{Field: "analog_output", Port: "ao2", Channel: 1},
			{Field: "digital_output", Port: "port0/line7", Channel: 4},
		}))
		Expect(d.AnalogOutput[2]).To(Equal(v2.AnalogOutputChannels{Command: key(9)}))
		Expect(d.DigitalOutput[0].Lines).To(Equal(map[uint8]channel.CommandStatePair{
			7: {Command: 9},
		}))
	})

	It("Should remove a repeated temperature, counter, and digital input", func() {
		d := v2.Device{
			AnalogInput: v2.AnalogInputPorts{
				Temperature: key(1),
				Channels:    map[uint16]channel.Key{0: 1},
			},
			CounterInput: map[uint16]v2.CounterInputChannels{1: {Channel: key(1)}},
			DigitalInput: map[uint16]v2.DigitalInputChannels{
				0: {Lines: map[uint8]channel.Key{0: 1, 1: 2}},
				1: {Lines: map[uint8]channel.Key{0: 2}},
			},
		}
		Expect(refs(v2.DropRepeats(&d))).To(Equal([]portRef{
			{Field: "analog_input.temperature", Port: "temperature", Channel: 1},
			{Field: "counter_input", Port: "ctr1", Channel: 1},
			{Field: "digital_input", Port: "port0/line0", Channel: 1},
			{Field: "digital_input", Port: "port1/line0", Channel: 2},
		}))
		Expect(d.AnalogInput.Temperature).To(BeNil())
		Expect(d.CounterInput).To(BeEmpty())
		Expect(d.DigitalInput).To(Equal(map[uint16]v2.DigitalInputChannels{
			0: {Lines: map[uint8]channel.Key{1: 2}},
		}))
	})

	It("Should keep a command channel that serves several outputs", func() {
		d := v2.Device{
			AnalogOutput: map[uint16]v2.AnalogOutputChannels{
				0: {Command: key(1), State: key(2)},
				1: {Command: key(1), State: key(3)},
			},
		}
		Expect(v2.DropRepeats(&d)).To(BeEmpty())
		Expect(d.AnalogOutput).To(HaveLen(2))
	})
})
