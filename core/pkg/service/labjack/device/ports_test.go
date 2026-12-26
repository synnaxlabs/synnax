// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
)

var _ = Describe("Ports", func() {
	DescribeTable("ComparePorts",
		func(a, b string, want int) {
			Expect(device.ComparePorts(a, b)).To(Equal(want))
		},
		Entry("a lower number first", "AIN2", "AIN10", -1),
		Entry("a higher number last", "AIN10", "AIN2", 1),
		Entry("the same port", "DIO4", "DIO4", 0),
		Entry("letters before numbers", "AIN10", "DIO0", -1),
		Entry("a name with no number", "DAC0", "DAC", 1),
	)

	Describe("PortChannels", func() {
		ports := func() device.T7Ports {
			return device.T7Ports{
				AnalogInput: map[device.T7AnalogInputPort]channel.Key{
					device.T7AnalogInputPortAin10: 1,
					device.T7AnalogInputPortAin2:  2,
				},
				DigitalOutput: map[device.T7DigitalPort]channel.CommandStatePair{
					device.T7DigitalPortDio0: {Command: 3, State: new(channel.Key(4))},
					device.T7DigitalPortDio1: {Command: 5},
				},
			}
		}

		It("Should give the inputs, then the states, each in port order", func() {
			pcs := device.PortChannels(ports())
			Expect(pcs).To(HaveLen(3))
			Expect(pcs[0]).To(SatisfyAll(
				HaveField("Field", "ports.analog_input"),
				HaveField("Port", "AIN2"),
				HaveField("Channel", channel.Key(2)),
			))
			Expect(pcs[1]).To(HaveField("Port", "AIN10"))
			Expect(pcs[2]).To(SatisfyAll(
				HaveField("Field", "ports.digital_output"),
				HaveField("Port", "DIO0"),
				HaveField("Channel", channel.Key(4)),
			))
		})

		It("Should delete an input on a drop", func() {
			p := ports()
			device.PortChannels(p)[0].Drop()
			Expect(p.AnalogInput).To(Equal(map[device.T7AnalogInputPort]channel.Key{
				device.T7AnalogInputPortAin10: 1,
			}))
		})

		It("Should keep the command of an output on a drop", func() {
			p := ports()
			device.PortChannels(p)[2].Drop()
			Expect(p.DigitalOutput[device.T7DigitalPortDio0]).
				To(Equal(channel.CommandStatePair{Command: 3}))
		})

		It("Should give nothing for no ports", func() {
			Expect(device.PortChannels(nil)).To(BeEmpty())
		})
	})
})
