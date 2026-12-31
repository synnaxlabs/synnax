// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Units of a program", func() {
	const (
		ignored = channel.UnitKey(telem.UnknownUnit)
		a       = channel.Key(1)
		b       = channel.Key(2)
	)

	DescribeTable("UnitOf",
		func(units map[channel.UnitKey]string, uses []channel.UnitUse, want string) {
			ch := channel.Channel{Virtual: true, RawKey: a, Unit: 1, Units: units}
			for i := range uses {
				uses[i].Channel = ch.Key()
			}
			Expect(channel.UnitOf(ch, uses)).To(Equal(want))
		},
		Entry("the unit of new samples for a program that names none",
			map[channel.UnitKey]string{0: "bar", 1: "psi"}, nil, "psi"),
		Entry("the first unit when new samples have none",
			map[channel.UnitKey]string{0: "bar"}, nil, "bar"),
		Entry("the unit that the program names",
			map[channel.UnitKey]string{0: "bar", 1: "psi"},
			[]channel.UnitUse{{Unit: 0}}, "bar"),
		Entry("no unit for a program that ignores it",
			map[channel.UnitKey]string{0: "bar", 1: "psi"},
			[]channel.UnitUse{{Unit: ignored}}, ""),
		Entry("no unit for a channel with none", nil, nil, ""),
	)

	It("Should take the unit of its own channel only", func() {
		ch := channel.Channel{RawKey: a, Units: map[channel.UnitKey]string{0: "psi"}}
		Expect(channel.UnitOf(ch, []channel.UnitUse{{Channel: b, Unit: ignored}})).
			To(Equal("psi"))
	})

	Describe("FirstUnits", func() {
		It("Should return the labels with a new unit and no old one", func() {
			labels := map[channel.Key]channel.UnitLabel{
				1: {New: "psi"}, 2: {Old: "psi", New: "bar"}, 3: {Old: "psi"},
			}
			Expect(channel.FirstUnits(labels)).
				To(Equal(map[channel.Key]channel.UnitLabel{1: {New: "psi"}}))
			Expect(labels).To(HaveLen(3))
		})
	})

	Describe("IgnoreUnits", func() {
		first := map[channel.Key]channel.UnitLabel{a: {New: "psi"}}

		It("Should ignore the first unit of each channel in use once", func() {
			Expect(channel.IgnoreUnits(nil, []channel.Key{a, b, a}, first)).
				To(Equal([]channel.UnitUse{{Channel: a, Unit: ignored}}))
		})

		It("Should keep the unit that the program names", func() {
			uses := []channel.UnitUse{{Channel: a, Unit: 3}}
			Expect(channel.IgnoreUnits(uses, []channel.Key{a}, first)).To(Equal(uses))
		})
	})

	Describe("FollowUnits", func() {
		It("Should drop the entries that ignore the unit of a channel", func() {
			uses := []channel.UnitUse{
				{Channel: a, Unit: ignored},
				{Channel: b, Unit: 1},
			}
			Expect(channel.FollowUnits(uses)).
				To(Equal([]channel.UnitUse{{Channel: b, Unit: 1}}))
			Expect(uses).To(HaveLen(2))
		})
	})

	Describe("WithFileUnits", func() {
		It("Should keep the units when the file ignores the same channels", func() {
			uses := []channel.UnitUse{
				{Channel: a, Unit: ignored}, {Channel: b, Unit: 1},
			}
			Expect(channel.WithFileUnits(
				uses, []channel.UnitUse{{Channel: a, Unit: ignored}},
			)).To(Equal(uses))
		})

		It("Should ignore only the channels of the file", func() {
			uses := []channel.UnitUse{
				{
					Channel: a,
					Unit:    ignored,
				},
				{Channel: b, Unit: 1},
				{Channel: 3, Unit: 2},
			}
			Expect(channel.WithFileUnits(
				uses, []channel.UnitUse{{Channel: b, Unit: ignored}},
			)).To(Equal([]channel.UnitUse{
				{Channel: 3, Unit: 2}, {Channel: b, Unit: ignored},
			}))
			Expect(uses).To(HaveLen(3))
		})
	})

	Describe("KeepUnits", func() {
		It("Should drop the units of the channels that are not in use", func() {
			uses := []channel.UnitUse{{Channel: a}, {Channel: b}}
			Expect(channel.KeepUnits(uses, []channel.Key{b})).
				To(Equal([]channel.UnitUse{{Channel: b}}))
			Expect(uses).To(Equal([]channel.UnitUse{{Channel: a}, {Channel: b}}))
		})
	})
})
