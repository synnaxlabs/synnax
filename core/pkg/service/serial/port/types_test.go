// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package port_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Port", func() {
	valid := port.Port{
		Key:  uuid.New(),
		Rack: 1,
		Name: "GPS receiver",
		Path: "/dev/ttyUSB0",
		Line: port.Line{
			BaudRate:    115200,
			DataBits:    8,
			Parity:      port.ParityEven,
			StopBits:    port.StopBitsTwo,
			FlowControl: port.FlowControlHardware,
		},
		Reads: map[string]port.ReadChannels{
			"entry#message": {Index: 1, Channels: map[string]channel.Key{"/lat": 2}},
		},
		Writes: map[string]port.WriteChannel{"target#cmd": {Channel: 3}},
	}
	with := func(change func(*port.Port)) port.Port {
		p := valid
		change(&p)
		return p
	}

	It("Should keep the port through JSON", func() {
		var got port.Port
		Expect(json.Unmarshal(MustSucceed(json.Marshal(valid)), &got)).To(Succeed())
		Expect(got).To(Equal(valid))
	})

	It("Should default to no reads and no writes", func() {
		var got port.Port
		Expect(json.Unmarshal(
			[]byte(`{"rack":1,"name":"GPS","path":"COM3","line":{}}`),
			&got,
		)).To(Succeed())
		Expect(got.Reads).To(BeEmpty())
		Expect(got.Writes).To(BeEmpty())
	})

	It("Should apply the line defaults", func() {
		var got port.Port
		Expect(json.Unmarshal(
			[]byte(`{"rack":1,"name":"GPS","path":"COM3","line":{}}`),
			&got,
		)).To(Succeed())
		Expect(got.Line).To(Equal(port.Line{
			BaudRate:    9600,
			DataBits:    8,
			Parity:      port.ParityNone,
			StopBits:    port.StopBitsOne,
			FlowControl: port.FlowControlNone,
		}))
	})

	It("Should accept a valid port", func() {
		Expect(valid.Validate()).To(Succeed())
	})

	DescribeTable("Should reject an invalid port",
		func(p port.Port, field string) {
			Expect(p.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("with no rack", with(func(p *port.Port) { p.Rack = 0 }), "rack"),
		Entry("with no name", with(func(p *port.Port) { p.Name = "" }), "name"),
		Entry("with no path", with(func(p *port.Port) { p.Path = "" }), "path"),
		Entry("with a baud rate of zero", with(func(p *port.Port) {
			p.Line.BaudRate = 0
		}), "baud_rate"),
		Entry("with four data bits", with(func(p *port.Port) {
			p.Line.DataBits = 4
		}), "data_bits"),
		Entry("with an unknown parity", with(func(p *port.Port) {
			p.Line.Parity = "third"
		}), "parity"),
	)
})
