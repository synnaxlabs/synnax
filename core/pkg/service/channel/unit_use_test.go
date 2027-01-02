// Copyright 2027 Synnax Labs, Inc.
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
		Entry("the unit of a channel created with one",
			map[channel.UnitKey]string{0: "psi", 40_000: "bar"}, channel.UnitKey(0),
			true),
		Entry("a unit without its text",
			map[channel.UnitKey]string{1: "", 40_000: "bar"}, channel.UnitKey(1), true),
		Entry("the next unit of a channel whose units all lost their text",
			map[channel.UnitKey]string{1: "", 40_000: "bar"}, channel.UnitKey(40_000),
			true),
		Entry(
			"a later unit with the text of the first one",
			map[channel.UnitKey]string{
				1:      "bar",
				40_000: "bar",
			},
			channel.UnitKey(40_000),
			false,
		),
		Entry("older samples in the first unit",
			map[channel.UnitKey]string{0: "psi", 1: "psi"}, channel.UnitKey(0), true),
		Entry("older samples in another unit",
			map[channel.UnitKey]string{0: "kPa", 1: "psi"}, channel.UnitKey(0), false),
		Entry("older samples before a unit without its text",
			map[channel.UnitKey]string{0: "kPa", 1: ""}, channel.UnitKey(0), true),
		Entry("samples with no unit",
			map[channel.UnitKey]string{1: "psi"}, channel.UnitKey(0), true),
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

	Describe("Samples in a new unit", func() {
		const later = channel.UnitKey(40_000)
		// in returns a channel of whole numbers that was in psi, and is now in the unit
		// that text names.
		in := func(text string) channel.Channel {
			ch := channel.Channel{
				RawKey:   a,
				DataType: telem.Int16T,
				Units:    map[channel.UnitKey]string{0: "psi"},
			}
			if text != "psi" {
				ch.Unit, ch.Units[later] = later, text
			}
			return ch
		}
		psi, follows := []channel.UnitUse{{Channel: a}}, []channel.UnitUse(nil)

		DescribeTable("TypeOf",
			func(text string, uses []channel.UnitUse, want telem.DataType) {
				Expect(channel.TypeOf(in(text), uses)).To(Equal(want))
			},
			Entry("a program that follows the unit", "bar", follows, telem.Int16T),
			Entry("a program in another unit", "bar", psi, telem.Float64T),
			Entry("a program in the same unit", "psi", psi, telem.Int16T),
		)

		DescribeTable("SampleChanges with another unit",
			func(prev, next string, uses []channel.UnitUse, want string) {
				var changes []channel.ProgramChange
				if want != "" {
					changes = []channel.ProgramChange{{Message: want}}
				}
				Expect(channel.Change{Prev: in(prev), Next: in(next)}.
					SampleChanges(uses)).To(Equal(changes))
			},
			Entry("a unit that does not convert", "psi", "V", follows,
				"skips each new sample, since V does not convert to psi"),
			Entry("a unit that converts", "psi", "bar", follows, ""),
			Entry("no unit", "psi", "", follows, ""),
			Entry("a program that names the unit", "psi", "V", psi,
				"skips each new sample, since V does not convert to psi"),
			Entry("a program that skipped the samples before", "A", "V", psi, ""),
			Entry("a program from before the unit", "psi", "V",
				[]channel.UnitUse{{Channel: a, Unit: ignored}},
				"skips each new sample, since V does not convert to psi"),
		)

		DescribeTable("WriteChanges",
			func(prev, next string, uses []channel.UnitUse, want string) {
				var changes []channel.ProgramChange
				if want != "" {
					changes = []channel.ProgramChange{{Message: want}}
				}
				Expect(channel.Change{Prev: in(prev), Next: in(next)}.
					WriteChanges(uses)).To(Equal(changes))
			},
			Entry("a unit that does not convert", "psi", "V", follows,
				"writes each sample in psi, which does not convert to V"),
			Entry("a unit that converts", "psi", "bar", follows, ""),
			Entry("no unit", "psi", "", follows, ""),
			Entry("a program that names the unit", "psi", "V", psi,
				"writes each sample in psi, which does not convert to V"),
			Entry("a program that did not convert before", "A", "V", psi, ""),
		)

		DescribeTable("SampleChanges with a corrected unit",
			func(has, corrected [2]string, uses []channel.UnitUse, want string) {
				// The channel had the first text, and has the second one now.
				in := func(texts [2]string) channel.Channel {
					return channel.Channel{
						RawKey: a,
						Unit:   later,
						Units: map[channel.UnitKey]string{
							0:     texts[0],
							later: texts[1],
						},
					}
				}
				var changes []channel.ProgramChange
				if want != "" {
					changes = []channel.ProgramChange{{Message: want}}
				}
				Expect(channel.Change{Prev: in(has), Next: in(corrected)}.
					SampleChanges(uses)).To(Equal(changes))
			},
			Entry("another unit of the program", [2]string{"psi", "bar"},
				[2]string{"kPa", "bar"}, psi,
				"converts each new sample from bar to kPa"),
			Entry("another unit of the channel", [2]string{"psi", "bar"},
				[2]string{"psi", "kPa"}, psi,
				"converts each new sample from kPa to psi"),
			Entry("a conversion that goes away", [2]string{"psi", "bar"},
				[2]string{"bar", "bar"}, psi,
				"converts each new sample from bar to psi until this change"),
			Entry("a unit that does not convert", [2]string{"psi", "bar"},
				[2]string{"V", "bar"}, psi,
				"skips each new sample, since bar does not convert to V"),
			Entry("samples that convert again", [2]string{"V", "bar"},
				[2]string{"psi", "bar"}, psi,
				"converts each new sample from bar to psi"),
			Entry("samples that need no conversion again", [2]string{"V", "bar"},
				[2]string{"bar", "bar"}, psi,
				"skips each new sample until this change"),
			Entry("samples that still do not convert", [2]string{"V", "bar"},
				[2]string{"A", "bar"}, psi, ""),
			Entry("another name of one size", [2]string{"mbar", "bar"},
				[2]string{"hPa", "bar"}, psi, ""),
			Entry("a program that follows the unit", [2]string{"psi", "bar"},
				[2]string{"kPa", "bar"}, follows, ""),
			Entry("a program from before the unit", [2]string{"psi", "bar"},
				[2]string{"kPa", "bar"},
				[]channel.UnitUse{{Channel: a, Unit: ignored}},
				"converts each new sample from bar to kPa"),
		)

		It("Should give a program with no unit every sample", func() {
			none := in("")
			volts := none
			volts.Unit = later + 1
			volts.Units = map[channel.UnitKey]string{
				0:          "psi",
				later:      "",
				volts.Unit: "V",
			}
			Expect(channel.Change{Prev: none, Next: volts}.
				SampleChanges([]channel.UnitUse{{Channel: a, Unit: later}})).To(BeNil())
		})
	})

	DescribeTable("First",
		func(change channel.UnitChange, want bool) {
			Expect(change.First()).To(Equal(want))
		},
		Entry("a label of a channel with no unit",
			channel.UnitChange{New: "psi"}, true),
		Entry("another label", channel.UnitChange{Old: "psi", New: "bar"}, false),
		Entry("an empty label", channel.UnitChange{Old: "psi"}, false),
		Entry("a move to a unit that nobody knows",
			channel.UnitChange{Moved: true}, false),
		Entry("a move", channel.UnitChange{Moved: true, Old: "psi", New: "bar"}, false),
	)

	Describe("UsesAfter", func() {
		first := map[channel.Key]channel.UnitChange{a: {New: "psi"}}

		It("Should ignore the first unit of each channel in use once", func() {
			Expect(channel.UsesAfter(first, nil, []channel.Key{a, b, a})).
				To(Equal([]channel.UnitUse{{Channel: a, Unit: ignored}}))
		})

		It("Should keep the other entries and not change uses", func() {
			uses := []channel.UnitUse{{Channel: b, Unit: 1}}
			Expect(channel.UsesAfter(first, uses, []channel.Key{a})).
				To(Equal([]channel.UnitUse{
					{Channel: b, Unit: 1}, {Channel: a, Unit: ignored},
				}))
			Expect(uses).To(HaveLen(1))
		})

		It("Should keep the unit that the program names", func() {
			uses := []channel.UnitUse{{Channel: a, Unit: 3}}
			Expect(channel.UsesAfter(first, uses, []channel.Key{a})).To(Equal(uses))
		})

		It("Should change only the channels in use, and each one once", func() {
			healed := map[channel.UnitKey]channel.UnitKey{1: 2, 2: 3}
			changes := map[channel.Key]channel.UnitChange{
				a: {Moved: true, Healed: healed}, b: {New: "psi"},
			}
			uses := []channel.UnitUse{{Channel: a, Unit: 1}}
			Expect(channel.UsesAfter(changes, uses, []channel.Key{a, a})).
				To(Equal([]channel.UnitUse{{Channel: a, Unit: 2}}))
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

	Describe("DropUnit", func() {
		It("Should drop the unit of the channel", func() {
			uses := []channel.UnitUse{{Channel: a}, {Channel: b}}
			Expect(channel.DropUnit(uses, a)).To(Equal([]channel.UnitUse{{Channel: b}}))
			Expect(uses).To(Equal([]channel.UnitUse{{Channel: a}, {Channel: b}}))
		})
	})

	Describe("UsedUnits", func() {
		It("Should drop the units of the channels that are not in use", func() {
			uses := []channel.UnitUse{{Channel: a}, {Channel: b}}
			Expect(channel.UsedUnits(uses, []channel.Key{b})).
				To(Equal([]channel.UnitUse{{Channel: b}}))
			Expect(uses).To(Equal([]channel.UnitUse{{Channel: a}, {Channel: b}}))
		})
	})
})
