// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bus_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Bus", func() {
	valid := bus.Bus{
		Key:        uuid.New(),
		Rack:       1,
		Name:       "Engine bus",
		Adapter:    bus.Adapter{Variant: bus.SocketcanAdapter{Interface: "can0"}},
		Bitrate:    500000,
		Fd:         &bus.FD{DataBitrate: 2000000},
		ListenOnly: true,
		Reads: map[string]bus.ReadChannels{
			"entry#message": {Index: 1, Channels: map[string]channel.Key{"/rpm": 2}},
		},
		Writes: map[string]bus.WriteChannel{"target#cmd": {Channel: 3}},
	}
	with := func(change func(*bus.Bus)) bus.Bus {
		b := valid
		change(&b)
		return b
	}

	kvaser := bus.KvaserAdapter{Ean: "73-30130-01424-4", Serial: 21728, Interface: 1}
	gsUSB := bus.GsUSBAdapter{Serial: "0042002F3033510D35323839", Interface: 1}

	DescribeTable(
		"Should keep the bus through JSON",
		func(b bus.Bus) {
			var got bus.Bus
			Expect(json.Unmarshal(MustSucceed(json.Marshal(b)), &got)).To(Succeed())
			Expect(got).To(Equal(b))
		},
		Entry("with a SocketCAN adapter", valid),
		Entry("with a Kvaser adapter", with(func(b *bus.Bus) {
			b.Adapter = bus.Adapter{Variant: kvaser}
		})),
		Entry("with a gs_usb adapter", with(func(b *bus.Bus) {
			b.Adapter = bus.Adapter{Variant: gsUSB}
		})),
	)

	It("Should apply the defaults", func() {
		var got bus.Bus
		Expect(json.Unmarshal([]byte(`{
			"rack":1,
			"name":"Engine bus",
			"adapter":{"backend":"socketcan","interface":"can0"}
		}`), &got)).To(Succeed())
		Expect(got.Adapter).
			To(Equal(bus.Adapter{Variant: bus.SocketcanAdapter{Interface: "can0"}}))
		Expect(got.Bitrate).To(Equal(uint32(500000)))
		Expect(got.Fd).To(BeNil())
		Expect(got.ListenOnly).To(BeFalse())
		Expect(got.Reads).To(BeEmpty())
		Expect(got.Writes).To(BeEmpty())
	})

	It("Should apply the CAN FD data bitrate default", func() {
		var got bus.Bus
		Expect(json.Unmarshal(
			[]byte(`{"rack":1,"name":"Engine bus","fd":{}}`),
			&got,
		)).To(Succeed())
		Expect(got.Fd).To(Equal(&bus.FD{DataBitrate: 2000000}))
	})

	DescribeTable(
		"Should accept a valid bus",
		func(b bus.Bus) { Expect(b.Validate()).To(Succeed()) },
		Entry("with a SocketCAN adapter", valid),
		Entry("with a Kvaser adapter", with(func(b *bus.Bus) {
			b.Adapter = bus.Adapter{Variant: kvaser}
		})),
		Entry("with a virtual Kvaser adapter", with(func(b *bus.Bus) {
			b.Adapter = bus.Adapter{
				Variant: bus.KvaserAdapter{Ean: "00-00000-00000-0"},
			}
		})),
		Entry("with a gs_usb adapter", with(func(b *bus.Bus) {
			b.Adapter = bus.Adapter{Variant: gsUSB}
		})),
	)

	DescribeTable(
		"Should reject an invalid bus",
		func(b bus.Bus, field string) {
			Expect(b.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field)),
			))
		},
		Entry("with no rack", with(func(b *bus.Bus) { b.Rack = 0 }), "rack"),
		Entry("with no name", with(func(b *bus.Bus) { b.Name = "" }), "name"),
		Entry("with no adapter", with(func(b *bus.Bus) {
			b.Adapter = bus.Adapter{}
		}), "adapter.backend"),
		Entry("with no interface", with(func(b *bus.Bus) {
			b.Adapter = bus.Adapter{Variant: bus.SocketcanAdapter{}}
		}), "adapter.interface"),
		Entry("with no EAN", with(func(b *bus.Bus) {
			b.Adapter = bus.Adapter{Variant: bus.KvaserAdapter{Serial: 21728}}
		}), "adapter.ean"),
		Entry("with an EAN that has no dashes", with(func(b *bus.Bus) {
			b.Adapter = bus.Adapter{Variant: bus.KvaserAdapter{Ean: "7330130014244"}}
		}), "EAN must be in the form 73-30130-01424-4"),
		Entry("with a serial number past 2^53 - 1", with(func(b *bus.Bus) {
			b.Adapter = bus.Adapter{Variant: bus.KvaserAdapter{
				Ean:    kvaser.Ean,
				Serial: 1 << 53,
			}}
		}), "adapter.serial"),
		Entry("with a gs_usb adapter that has no serial number", with(
			func(b *bus.Bus) {
				b.Adapter = bus.Adapter{Variant: bus.GsUSBAdapter{}}
			},
		), "adapter.serial"),
		Entry("with a bitrate of zero", with(func(b *bus.Bus) {
			b.Bitrate = 0
		}), "bitrate"),
		Entry("with a CAN FD data bitrate of zero", with(func(b *bus.Bus) {
			b.Fd = &bus.FD{}
		}), "data_bitrate"),
	)

	It("Should reject an adapter with an unknown backend", func() {
		var got bus.Bus
		Expect(json.Unmarshal([]byte(`{
			"rack":1,
			"name":"Engine bus",
			"adapter":{"backend":"pcan","interface":"can0"}
		}`), &got)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`unknown backend "pcan"`)),
		))
	})
})
