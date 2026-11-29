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
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device/pb"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func newHardware() *device.Hardware {
	return &device.Hardware{
		AnalogInputs: []device.AnalogInputPort{{
			Port: 1,
			TerminalConfigs: []device.TerminalConfig{
				device.TerminalConfigRse,
				device.TerminalConfigDiff,
			},
			DefaultTerminalConfig: new(device.TerminalConfigDiff),
			Types: []device.AIChannelType{
				device.AIChannelTypeAIVoltage,
			},
			Negative: new(uint16(9)),
		}},
		AnalogOutputs: []device.AnalogOutputPort{{
			Port:            0,
			TerminalConfigs: []device.TerminalConfig{device.TerminalConfigRse},
			Types:           []device.AOChannelType{device.AOChannelTypeAOVoltage},
		}},
		CounterInputs: []device.CounterPort{
			{Port: 0, Types: []device.CIChannelType{device.CIChannelTypeCIFrequency}},
		},
		CounterOutputs: []device.CounterPort{
			{Port: 1, Types: []device.CIChannelType{}},
		},
		DigitalPorts:           []device.DigitalPort{{Port: 0, Lines: 8, Input: true}},
		Terminals:              []string{"PFI0"},
		AIMinRate:              new(telem.Rate(1)),
		AIMaxSingleChannelRate: new(250 * telem.Kilohertz),
		AIMaxMultiChannelRate:  new(250 * telem.Kilohertz),
		AOMaxRate:              new(telem.Kilohertz),
		AIVoltageRanges:        []spatial.ClosedBounds{{Lower: -10, Upper: 10}},
		AICurrentRanges:        []spatial.ClosedBounds{{Lower: -0.02, Upper: 0.02}},
		AOVoltageRanges:        []spatial.ClosedBounds{{Lower: -10, Upper: 10}},
		AOCurrentRanges:        []spatial.ClosedBounds{},
	}
}

var _ = Describe("Translator", func() {
	It("Should round trip a device with its port maps and status", func() {
		key := uuid.New()
		chassisKey := uuid.New()
		d := device.Device{
			Key:          key,
			Rack:         rack.NewKey(1, 2),
			Name:         "Module",
			Serial:       new("01A"),
			ResourceName: "{GUID}",
			Model:        "NI 9205",
			Chassis:      &chassisKey,
			Hardware:     newHardware(),
			Identifier:   new("mod1"),
			AnalogInput: device.AnalogInputPorts{
				Index:       new(channel.Key(1)),
				Temperature: new(channel.Key(2)),
				Channels:    map[uint16]channel.Key{3: 4},
			},
			AnalogOutput: map[uint16]device.AnalogOutputChannels{
				1: {
					StateIndex: new(channel.Key(5)),
					Command:    new(channel.Key(6)),
					State:      new(channel.Key(7)),
				},
			},
			CounterInput: map[uint16]device.CounterInputChannels{
				2: {Index: new(channel.Key(8)), Channel: new(channel.Key(9))},
			},
			DigitalInput: map[uint16]device.DigitalInputChannels{
				0: {Index: new(channel.Key(10)), Lines: map[uint8]channel.Key{7: 11}},
			},
			DigitalOutput: map[uint16]device.DigitalOutputChannels{
				1: {
					StateIndex: new(channel.Key(12)),
					Lines: map[uint8]device.CommandStatePair{
						255: {
							Command: new(channel.Key(13)),
							State:   new(channel.Key(14)),
						},
					},
				},
			},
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

	It("Should reject a line number that does not fit in a byte", func() {
		translated := MustSucceed(
			pb.DigitalInputChannelsToPB(device.DigitalInputChannels{}),
		)
		translated.Lines = map[uint32]uint32{256: 1}
		Expect(pb.DigitalInputChannelsFromPB(translated)).Error().
			To(MatchError(validate.ErrValidation))
	})

	It("Should reject a port number that does not fit in 16 bits", func() {
		translated := MustSucceed(pb.DeviceToPB(device.Device{Key: uuid.New()}))
		translated.CounterInput = map[uint32]*pb.CounterInputChannels{65536: {}}
		Expect(pb.DeviceFromPB(translated)).Error().
			To(MatchError(validate.ErrValidation))
	})

	It("Should reject an unknown terminal configuration", func() {
		hw := newHardware()
		hw.AnalogInputs[0].DefaultTerminalConfig = new(device.TerminalConfig("Bogus"))
		Expect(pb.HardwareToPB(*hw)).Error().
			To(MatchError(ContainSubstring("unrecognized device.TerminalConfig value")))
	})

	DescribeTable("Should round trip an update", func(u device.Update) {
		translated := MustSucceed(pb.UpdateToPB(u))
		Expect(pb.UpdateFromPB(translated)).To(Equal(u))
	},
		Entry("of the identity group", device.Update{Variant: device.IdentityUpdate{
			Identity: device.Identity{
				Rack:         rack.NewKey(1, 2),
				Serial:       new("01A"),
				ResourceName: "{GUID}",
				Model:        "NI 9205",
				Hardware:     newHardware(),
			},
		}}),
		Entry("of the configuration group", device.Update{
			Variant: device.ConfigurationUpdate{Configuration: device.Configuration{
				Name:       "Module",
				Identifier: new("mod1"),
				AnalogInput: device.AnalogInputPorts{
					Channels: map[uint16]channel.Key{3: 4},
				},
				AnalogOutput:  map[uint16]device.AnalogOutputChannels{},
				CounterInput:  map[uint16]device.CounterInputChannels{},
				DigitalInput:  map[uint16]device.DigitalInputChannels{},
				DigitalOutput: map[uint16]device.DigitalOutputChannels{},
			}},
		}),
	)
})
