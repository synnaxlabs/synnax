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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/can/bus"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Actions", func() {
	var base bus.Bus
	BeforeEach(func() {
		base = bus.Bus{
			Key:     uuid.New(),
			Rack:    1,
			Name:    "Engine bus",
			Adapter: bus.Adapter{Variant: bus.SocketcanAdapter{Interface: "can0"}},
			Bitrate: 500000,
		}
	})
	set := func(path []string, value any) bus.Action {
		return bus.NewSetAction(bus.SetPayload{Path: path, Value: value})
	}

	It("Should reject a create", func() {
		Expect(bus.Reduce(
			base,
			bus.NewCreateAction(bus.CreatePayload{Bus: base}),
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"only the Core dispatches a CAN bus create",
			)),
		))
	})

	It("Should set the bitrate and keep the adapter", func() {
		res := MustSucceed(bus.Reduce(base, set([]string{"bitrate"}, 250000)))
		Expect(res.Bitrate).To(Equal(uint32(250000)))
		Expect(res.Adapter).To(Equal(base.Adapter))
	})

	It("Should set the interface of the adapter", func() {
		res := MustSucceed(bus.Reduce(
			base,
			set([]string{"adapter", "interface"}, "vcan0"),
		))
		Expect(res.Adapter).
			To(Equal(bus.Adapter{Variant: bus.SocketcanAdapter{Interface: "vcan0"}}))
	})

	It("Should replace the adapter", func() {
		res := MustSucceed(bus.Reduce(base, set(
			[]string{"adapter"},
			map[string]any{"backend": "socketcan", "interface": "vcan1"},
		)))
		Expect(res.Adapter).
			To(Equal(bus.Adapter{Variant: bus.SocketcanAdapter{Interface: "vcan1"}}))
	})

	It("Should set and remove the CAN FD settings", func() {
		res := MustSucceed(bus.Reduce(
			base,
			set([]string{"fd"}, map[string]any{"data_bitrate": 5000000}),
		))
		Expect(res.Fd).To(Equal(&bus.FD{DataBitrate: 5000000}))
		res = MustSucceed(bus.Reduce(res, bus.NewRemoveAction(
			bus.RemovePayload{Path: []string{}, Key: "fd"},
		)))
		Expect(res.Fd).To(BeNil())
	})

	DescribeTable("Should refuse to remove a required field",
		func(path []string, key string) {
			Expect(bus.Reduce(base, bus.NewRemoveAction(
				bus.RemovePayload{Path: path, Key: key},
			))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the document requires a value")),
			))
		},
		Entry("the adapter", []string{}, "adapter"),
		Entry("the interface", []string{"adapter"}, "interface"),
		Entry("the bitrate", []string{}, "bitrate"),
	)

	It("Should refuse an insert into the CAN FD settings", func() {
		base.Fd = &bus.FD{DataBitrate: 2000000}
		Expect(bus.Reduce(base, bus.NewInsertAction(bus.InsertPayload{
			Path:  []string{"fd"},
			Value: map[string]any{"key": "a"},
		}))).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("[fd]: the value is not a list")),
		))
	})

	DescribeTable("Should reject a path that names no editable field",
		func(path []string) {
			Expect(bus.Reduce(base, set(path, "x"))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the path names no editable field")),
			))
		},
		Entry("the key", []string{"key"}),
		Entry("the status", []string{"status"}),
	)
})
