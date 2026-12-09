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
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port/pb"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func newLine() port.Line {
	return port.Line{
		BaudRate:    9600,
		DataBits:    8,
		Parity:      port.ParityNone,
		StopBits:    port.StopBitsOne,
		FlowControl: port.FlowControlNone,
	}
}

func roundTrip(l port.Line) {
	GinkgoHelper()
	Expect(pb.LineFromPB(MustSucceed(pb.LineToPB(l)))).To(Equal(l))
}

var _ = Describe("Translator", func() {
	It("Should round trip a port with its line and status", func() {
		key := uuid.New()
		p := port.Port{
			Key:  key,
			Rack: rack.NewKey(1, 2),
			Name: "GPS receiver",
			Path: "/dev/ttyUSB0",
			Line: port.Line{
				BaudRate:    115200,
				DataBits:    7,
				Parity:      port.ParityEven,
				StopBits:    port.StopBitsOneAndHalf,
				FlowControl: port.FlowControlHardware,
			},
			Status: &port.Status{
				Key:     "status",
				Owner:   new(port.ResourceID(key)),
				Variant: status.VariantSuccess,
				Message: "Port open",
				Labels:  []label.Key{uuid.New()},
				Details: port.StatusDetails{Rack: rack.NewKey(1, 2), Port: key},
			},
		}
		encoded := MustSucceed(pb.PortToPB(p))
		Expect(pb.PortFromPB(encoded)).To(Equal(p))
	})

	DescribeTable("Should round trip each parity",
		func(parity port.Parity) {
			l := newLine()
			l.Parity = parity
			roundTrip(l)
		},
		Entry("none", port.ParityNone),
		Entry("even", port.ParityEven),
		Entry("odd", port.ParityOdd),
		Entry("mark", port.ParityMark),
		Entry("space", port.ParitySpace),
	)

	DescribeTable("Should round trip each stop bits value",
		func(stopBits port.StopBits) {
			l := newLine()
			l.StopBits = stopBits
			roundTrip(l)
		},
		Entry("one", port.StopBitsOne),
		Entry("one and a half", port.StopBitsOneAndHalf),
		Entry("two", port.StopBitsTwo),
	)

	DescribeTable("Should round trip each flow control",
		func(flowControl port.FlowControl) {
			l := newLine()
			l.FlowControl = flowControl
			roundTrip(l)
		},
		Entry("none", port.FlowControlNone),
		Entry("hardware", port.FlowControlHardware),
		Entry("software", port.FlowControlSoftware),
	)

	DescribeTable("Should reject a line value that has no protobuf enum",
		func(edit func(*port.Line), msg string) {
			l := newLine()
			edit(&l)
			Expect(pb.LineToPB(l)).Error().To(MatchError(ContainSubstring(msg)))
		},
		Entry("parity", func(l *port.Line) { l.Parity = "bogus" }, "port.Parity"),
		Entry("stop bits", func(l *port.Line) { l.StopBits = "3" }, "port.StopBits"),
		Entry(
			"flow control",
			func(l *port.Line) { l.FlowControl = "bogus" },
			"port.FlowControl",
		),
	)

	DescribeTable("Should reject a protobuf line with an unspecified enum",
		func(edit func(*pb.Line), msg string) {
			encoded := MustSucceed(pb.LineToPB(newLine()))
			edit(encoded)
			Expect(pb.LineFromPB(encoded)).Error().To(MatchError(ContainSubstring(msg)))
		},
		Entry(
			"parity",
			func(l *pb.Line) { l.Parity = pb.Parity_PARITY_UNSPECIFIED },
			"unrecognized Parity",
		),
		Entry(
			"stop bits",
			func(l *pb.Line) { l.StopBits = pb.StopBits_STOP_BITS_UNSPECIFIED },
			"unrecognized StopBits",
		),
		Entry(
			"flow control",
			func(l *pb.Line) { l.FlowControl = pb.FlowControl_FLOW_CONTROL_UNSPECIFIED },
			"unrecognized FlowControl",
		),
	)

	It("Should reject data bits that do not fit in a byte", func() {
		encoded := MustSucceed(pb.LineToPB(newLine()))
		encoded.DataBits = 256
		Expect(pb.LineFromPB(encoded)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("256 is out of range")),
		))
	})
})
