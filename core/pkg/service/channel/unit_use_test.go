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
		func(
			units map[channel.UnitKey]string,
			uses []channel.UnitUse,
			wantKey channel.UnitKey,
			wantText string,
		) {
			ch := channel.Channel{Virtual: true, RawKey: a, Unit: 1, Units: units}
			for i := range uses {
				uses[i].Channel = ch.Key()
			}
			key, text := channel.UnitOf(ch, uses)
			Expect(key).To(Equal(wantKey))
			Expect(text).To(Equal(wantText))
		},
		Entry(
			"the unit of new samples for a program that names none",
			map[channel.UnitKey]string{
				0: "bar",
				1: "psi",
			},
			nil,
			channel.UnitKey(1),
			"psi",
		),
		Entry("the first unit when new samples have none",
			map[channel.UnitKey]string{0: "bar"}, nil, channel.UnitKey(0), "bar"),
		Entry("the unit that the program names",
			map[channel.UnitKey]string{0: "bar", 1: "psi"},
			[]channel.UnitUse{{Unit: 0}}, channel.UnitKey(0), "bar"),
		Entry("the first unit without its text for a program that ignores it",
			map[channel.UnitKey]string{0: "bar", 1: "psi"},
			[]channel.UnitUse{{Unit: ignored}}, channel.UnitKey(0), ""),
		Entry("the stored numbers for a program from when a channel lost its unit",
			map[channel.UnitKey]string{0: "psi", 1: "", 2: "bar"},
			[]channel.UnitUse{{Unit: 1}}, channel.UnitKey(1), ""),
		Entry("the oldest samples for a program in a unit that lost its text",
			map[channel.UnitKey]string{0: "", 1: "bar"},
			[]channel.UnitUse{{Unit: 0}}, channel.UnitKey(0), ""),
		Entry("the first unit without its text for a program from before any unit",
			map[channel.UnitKey]string{1: "psi", 2: "bar"},
			[]channel.UnitUse{{Unit: 0}}, channel.UnitKey(1), ""),
		Entry("no unit for a channel with none", nil, nil, channel.UnitKey(0), ""),
	)

	It("Should take the unit of its own channel only", func() {
		ch := channel.Channel{RawKey: a, Units: map[channel.UnitKey]string{0: "psi"}}
		_, text := channel.UnitOf(ch, []channel.UnitUse{{Channel: b, Unit: ignored}})
		Expect(text).To(Equal("psi"))
	})

	DescribeTable("IsFirstUnit",
		func(units map[channel.UnitKey]string, key channel.UnitKey, want bool) {
			Expect(channel.IsFirstUnit(channel.Channel{Units: units}, key)).
				To(Equal(want))
		},
		Entry("the entry of the samples from before a label",
			map[channel.UnitKey]string{0: "psi", 1: "bar"}, channel.UnitKey(0), true),
		Entry("the first entry with text",
			map[channel.UnitKey]string{0: "", 1: "psi"}, channel.UnitKey(1), true),
		Entry("a later unit",
			map[channel.UnitKey]string{0: "psi", 1: "bar"}, channel.UnitKey(1), false),
		Entry("a channel with no unit", nil, channel.UnitKey(0), true),
	)

	DescribeTable("DataTypeIn",
		func(ch channel.Channel, key channel.UnitKey, want telem.DataType) {
			Expect(channel.DataTypeIn(ch, key)).To(Equal(want))
		},
		Entry("whole numbers in the unit of new samples",
			channel.Channel{
				DataType: telem.Int16T,
				Units:    map[channel.UnitKey]string{0: "psi"},
			}, channel.UnitKey(0), telem.Int16T),
		Entry("whole numbers in another unit",
			channel.Channel{
				DataType: telem.Int16T,
				Unit:     1,
				Units:    map[channel.UnitKey]string{0: "psi", 1: "bar"},
			}, channel.UnitKey(0), telem.Float64T),
		Entry("whole numbers in another entry with the same text",
			channel.Channel{
				DataType: telem.Int16T,
				Unit:     1,
				Units:    map[channel.UnitKey]string{0: "psi", 1: "psi"},
			}, channel.UnitKey(0), telem.Int16T),
		Entry("whole numbers whose new samples have no unit",
			channel.Channel{
				DataType: telem.Int16T,
				Unit:     1,
				Units:    map[channel.UnitKey]string{0: "psi", 1: ""},
			}, channel.UnitKey(0), telem.Int16T),
		Entry("float32 in another unit",
			channel.Channel{
				DataType: telem.Float32T,
				Unit:     1,
				Units:    map[channel.UnitKey]string{0: "psi", 1: "bar"},
			}, channel.UnitKey(0), telem.Float32T),
		Entry("times",
			channel.Channel{
				DataType: telem.TimestampT,
				Unit:     1,
				Units:    map[channel.UnitKey]string{0: "s", 1: "ms"},
			}, channel.UnitKey(0), telem.TimestampT),
	)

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
