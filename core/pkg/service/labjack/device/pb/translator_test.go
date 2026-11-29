// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var outputs = map[device.AnalogOutputPort]device.CommandStatePair{
	device.AnalogOutputPortDac0: {Command: 5, State: new(channel.Key(6))},
	device.AnalogOutputPortDac1: {Command: 7},
}

var _ = Describe("Translator", func() {
	It("Should round trip a device with its ports and status", func() {
		key := uuid.New()
		d := device.Device{
			Key:             key,
			Rack:            rack.NewKey(1, 2),
			Name:            "T7",
			Serial:          470012345,
			Connection:      device.ConnectionEthernet,
			Identifier:      "t7",
			ReadIndex:       new(channel.Key(1)),
			WriteStateIndex: new(channel.Key(2)),
			Model:           device.ModelT7,
			Ports: device.Ports{Variant: device.T7Ports{
				Mux80Attached: true,
				AnalogInput: map[device.T7AnalogInputPort]channel.Key{
					device.T7AnalogInputPortAin127: 3,
				},
				AnalogOutput: outputs,
				DigitalInput: map[device.T7DigitalPort]channel.Key{
					device.T7DigitalPortDio0: 4,
				},
				DigitalOutput: map[device.T7DigitalPort]device.CommandStatePair{
					device.T7DigitalPortDio4: {Command: 8, State: new(channel.Key(9))},
				},
			}},
			Status: &device.Status{
				Key:     "status",
				Owner:   new(device.ResourceID(key)),
				Variant: status.VariantSuccess,
				Message: "Device present",
				Labels:  []label.Key{uuid.New()},
				Details: device.StatusDetails{Rack: rack.NewKey(1, 2), Device: key},
			},
		}
		translated := MustSucceed(pb.DeviceToPB(d))
		Expect(pb.DeviceFromPB(translated)).To(Equal(d))
	})

	DescribeTable("Should round trip the ports of each model", func(p device.Ports) {
		translated := MustSucceed(pb.PortsToPB(p))
		Expect(pb.PortsFromPB(translated)).To(Equal(p))
	},
		Entry("T4", device.Ports{Variant: device.T4Ports{
			AnalogInput: map[device.T4AnalogInputPort]channel.Key{
				device.T4AnalogInputPortAin0: 1,
			},
			AnalogOutput: outputs,
			DigitalInput: map[device.T4DigitalPort]channel.Key{
				device.T4DigitalPortDio4: 2,
			},
			DigitalOutput: map[device.T4DigitalPort]device.CommandStatePair{
				device.T4DigitalPortDio5: {Command: 3},
			},
		}}),
		Entry("T8", device.Ports{Variant: device.T8Ports{
			AnalogInput: map[device.T8AnalogInputPort]channel.Key{
				device.T8AnalogInputPortAin0: 1,
			},
			AnalogOutput: outputs,
			DigitalInput: map[device.T8DigitalPort]channel.Key{
				device.T8DigitalPortDio0: 2,
			},
			DigitalOutput: map[device.T8DigitalPort]device.CommandStatePair{
				device.T8DigitalPortDio4: {Command: 3},
			},
		}}),
	)

	It("Should reject a port that the model does not have", func() {
		translated := MustSucceed(pb.T4PortsToPB(device.T4Ports{}))
		translated.DigitalInput = map[string]uint32{"DIO0": 1}
		Expect(pb.T4PortsFromPB(translated)).Error().
			To(MatchError(validate.ErrValidation))
	})

	It("Should reject ports without a model variant", func() {
		Expect(pb.PortsFromPB(&pb.Ports{})).Error().
			To(MatchError(validate.ErrValidation))
	})

	It("Should reject an unknown connection", func() {
		Expect(pb.ConnectionToPB(device.Connection("serial"))).Error().
			To(MatchError(ContainSubstring("unrecognized device.Connection value")))
	})
})
