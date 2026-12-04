// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package serial_test

import (
	"encoding/json/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/bus"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/serial"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"github.com/vmihailenco/msgpack/v5"
)

var _ = Describe("Properties", func() {
	valid := serial.Properties{
		Port:        "/dev/ttyUSB0",
		BaudRate:    115200,
		DataBits:    7,
		Parity:      port.ParityEven,
		StopBits:    port.StopBitsTwo,
		FlowControl: port.FlowControlHardware,
		Read: map[string]bus.ReadChannels{
			"entry#message": {Index: 1, Channels: map[string]channel.Key{"/temp": 2}},
		},
		Write: map[string]channel.Key{"target#field": 3},
	}
	defaults := port.Line{
		BaudRate:    9600,
		DataBits:    8,
		Parity:      port.ParityNone,
		StopBits:    port.StopBitsOne,
		FlowControl: port.FlowControlNone,
	}

	It("Should encode the line fields flat beside the port", func() {
		var flat map[string]any
		Expect(json.Unmarshal(MustSucceed(json.Marshal(valid)), &flat)).To(Succeed())
		Expect(flat).To(Equal(map[string]any{
			"port":         "/dev/ttyUSB0",
			"baud_rate":    float64(115200),
			"data_bits":    float64(7),
			"parity":       "even",
			"stop_bits":    "2",
			"flow_control": "hardware",
			"read": map[string]any{
				"entry#message": map[string]any{
					"index":    float64(1),
					"channels": map[string]any{"/temp": float64(2)},
				},
			},
			"write": map[string]any{"target#field": float64(3)},
		}))
	})

	It("Should keep the properties through JSON", func() {
		var got serial.Properties
		Expect(json.Unmarshal(MustSucceed(json.Marshal(valid)), &got)).To(Succeed())
		Expect(got).To(Equal(valid))
	})

	It("Should keep the properties through msgpack", func() {
		var got serial.Properties
		Expect(msgpack.Unmarshal(MustSucceed(msgpack.Marshal(valid)), &got)).
			To(Succeed())
		Expect(got).To(Equal(valid))
	})

	It("Should apply the line defaults to absent JSON fields", func() {
		var got serial.Properties
		Expect(json.Unmarshal(
			[]byte(`{"port":"COM3","parity":"odd"}`),
			&got,
		)).To(Succeed())
		want := defaults
		want.Parity = port.ParityOdd
		Expect(got).To(Equal(serial.Properties{Port: "COM3", Line: want}))
	})

	It("Should apply the line defaults to absent msgpack fields", func() {
		var got serial.Properties
		b := MustSucceed(msgpack.Marshal(map[string]any{"port": "COM3"}))
		Expect(msgpack.Unmarshal(b, &got)).To(Succeed())
		Expect(got).To(Equal(serial.Properties{Port: "COM3", Line: defaults}))
	})

	It("Should accept valid properties", func() {
		Expect(valid.Validate()).To(Succeed())
	})

	DescribeTable("Should reject invalid properties",
		func(change func(*serial.Properties), field string) {
			p := valid
			change(&p)
			Expect(p.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("with no port", func(p *serial.Properties) { p.Port = "" }, "port"),
		Entry("with four data bits", func(p *serial.Properties) {
			p.DataBits = 4
		}, "data_bits"),
		Entry("with an unknown parity", func(p *serial.Properties) {
			p.Parity = "weird"
		}, "parity"),
	)
})
