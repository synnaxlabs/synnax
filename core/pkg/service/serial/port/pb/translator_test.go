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
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port/pb"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	It("Should round trip a port with its line", func() {
		p := port.Port{
			Key:  uuid.New(),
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
		}
		encoded := MustSucceed(pb.PortToPB(p))
		Expect(pb.PortFromPB(encoded)).To(Equal(p))
	})

	DescribeTable("Should round trip each parity",
		func(parity port.Parity) {
			l := port.Line{
				BaudRate:    9600,
				DataBits:    8,
				Parity:      parity,
				StopBits:    port.StopBitsOne,
				FlowControl: port.FlowControlNone,
			}
			Expect(pb.LineFromPB(MustSucceed(pb.LineToPB(l)))).To(Equal(l))
		},
		Entry("none", port.ParityNone),
		Entry("even", port.ParityEven),
		Entry("odd", port.ParityOdd),
		Entry("mark", port.ParityMark),
		Entry("space", port.ParitySpace),
	)
})
