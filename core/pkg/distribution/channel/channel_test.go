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
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/x/math"
)

var _ = Describe("Key", func() {
	Describe("NewKey", func() {
		It("Should return the correct leaseholder for the key", func() {
			k := channel.NewKey(node.Key(1), 1)
			Expect(k.Lease()).To(Equal(node.Key(1)))
		})
		It("Should return the correct localKey for the key", func() {
			k := channel.NewKey(node.Key(1), 2)
			Expect(k.LocalKey()).To(Equal(channel.LocalKey(2)))
		})
		It(
			"Should correctly handle the maximum value of a 12 bit node key and 20 bit ts key",
			func() {
				k := channel.NewKey(
					node.Key(math.MaxUint12), channel.LocalKey(math.MaxUint20),
				)
				Expect(k.Lease()).To(Equal(node.Key(math.MaxUint12)))
				Expect(k.LocalKey()).To(Equal(channel.LocalKey(math.MaxUint20)))
			},
		)
	})
	Describe("Free", func() {
		It("Should return true if the channel is a free channel", func() {
			k := channel.NewKey(node.KeyFree, 1)
			Expect(k.Free()).To(BeTrue())
		})
		It("Should return false if the channel is leased to a node", func() {
			k := channel.NewKey(node.Key(1), 1)
			Expect(k.Free()).To(BeFalse())
		})
	})
	DescribeTable("String", func(k channel.Key, expected string) {
		Expect(k.String()).To(Equal(expected))
	},
		Entry("Should return the string representation of the key",
			channel.Key(42),
			"42",
		),
		Entry("Should work for 0", channel.Key(0), "0"),
		Entry(
			"Should work for max value",
			channel.NewKey(node.Key(math.MaxUint12), channel.LocalKey(math.MaxUint20)),
			"4294967295",
		),
	)
})

var _ = Describe("Assigned", func() {
	DescribeTable("Should report whether a key is the key of a channel",
		func(k channel.Key, expected bool) {
			Expect(k.Assigned()).To(Equal(expected))
		},
		Entry("a leased key", channel.NewKey(1, 2), true),
		Entry("a free key", channel.FreeKey+1, true),
		Entry("0", channel.Key(0), false),
		Entry("FreeKey", channel.FreeKey, false),
	)
})

var _ = Describe("Keys", func() {
	Describe("KeysFromUint32", func() {
		It(
			"Should correctly --reinterpret-- a slice of uint32 into a slice of keys",
			func() {
				uint32s := []uint32{1, 2, 3}
				keys := channel.KeysFromUint32(uint32s)
				Expect(keys).To(Equal(channel.Keys{1, 2, 3}))
			},
		)
	})
	Describe("Uint32", func() {
		It("Should correctly reinterpret the keys as a slice of uint32", func() {
			keys := channel.Keys{1, 2, 3}
			Expect(keys.Uint32()).To(Equal([]uint32{1, 2, 3}))
		})
	})
	Describe("Contains", func() {
		It("Should return true if the slice contains the given key", func() {
			keys := channel.Keys{1, 2, 3}
			Expect(keys.Contains(2)).To(BeTrue())
		})
		It("Should return false if the slice does not contain the given key", func() {
			keys := channel.Keys{1, 2, 3}
			Expect(keys.Contains(4)).To(BeFalse())
		})
	})
	Describe("Lookup", func() {
		DescribeTable("Should report whether the keys contain a key",
			func(n int) {
				l := channel.Keys{1, 2, 2, 3}.Lookup(n)
				Expect(l.Contains(2)).To(BeTrue())
				Expect(l.Contains(3)).To(BeTrue())
				Expect(l.Contains(4)).To(BeFalse())
			},
			Entry("by a scan for a few calls", 1),
			Entry("by a hash for many calls", 10_000),
		)
		DescribeTable("Should report no key for empty keys",
			func(n int) { Expect(channel.Keys{}.Lookup(n).Contains(1)).To(BeFalse()) },
			Entry("for a few calls", 1),
			Entry("for many calls", 10_000),
		)
	})
	Describe("Unique", func() {
		It("Should remove duplicate keys from the slice and return the result", func() {
			keys := channel.Keys{1, 2, 3, 2, 1}
			Expect(keys.Unique()).To(Equal(channel.Keys{1, 2, 3}))
		})
	})
})

var _ = Describe("Channel", func() {
	Describe("Key", func() {
		It("Should return the key of the channel", func() {
			Expect(channel.Channel{RawKey: 7}.Key()).To(Equal(channel.Key(7)))
		})
	})
	Describe("String", func() {
		It("Should include the name and key when the channel is named", func() {
			c := channel.Channel{Name: "temp", RawKey: 5}
			Expect(c.String()).To(Equal("[temp]<5>"))
		})
		It("Should include only the key when the channel is unnamed", func() {
			c := channel.Channel{RawKey: 5}
			Expect(c.String()).To(Equal("<5>"))
		})
	})
	DescribeTable(
		"LeasedVirtual",
		func(c channel.Channel, expected bool) {
			Expect(c.LeasedVirtual()).To(Equal(expected))
		},
		Entry(
			"a virtual channel that a node leases",
			channel.Channel{RawKey: channel.NewKey(1, 2), Virtual: true},
			true,
		),
		Entry(
			"a free virtual channel",
			channel.Channel{RawKey: channel.FreeKey + 2, Virtual: true},
			false,
		),
		Entry(
			"a stored channel",
			channel.Channel{RawKey: channel.NewKey(1, 2)},
			false,
		),
	)

	DescribeTable("FirstUnit",
		func(units map[uint16]string, want uint16) {
			Expect(channel.FirstUnit(units)).To(Equal(want))
		},
		Entry("the unit of samples from before a label",
			map[uint16]string{0: "psi", 1: "bar"}, uint16(0)),
		Entry("the first one with text",
			map[uint16]string{0: "", 2: "psi", 3: "bar"}, uint16(2)),
		Entry("none for units with no text", map[uint16]string{1: ""}, uint16(0)),
		Entry("none for a channel that never had one", nil, uint16(0)),
	)

	DescribeTable("FindUnit",
		func(unit uint16, text string, key uint16, found bool) {
			c := channel.Channel{
				Unit:  unit,
				Units: map[uint16]string{0: "bar", 1: "psi", 2: "bar", 3: "V", 4: ""},
			}
			got, ok := channel.FindUnit(c.Units, c.Unit, text)
			Expect(ok).To(Equal(found))
			Expect(got).To(Equal(key))
			got, ok = c.FindUnit(text)
			Expect(ok).To(Equal(found))
			Expect(got).To(Equal(key))
		},
		Entry("the unit of new samples", uint16(0), "bar", uint16(0), true),
		Entry("the highest key of an older unit", uint16(3), "bar", uint16(2), true),
		Entry("another way to write the unit", uint16(3), " PSI ", uint16(1), true),
		Entry("a unit that it never had", uint16(3), "kPa", uint16(0), false),
		Entry("no text", uint16(4), " ", uint16(0), false),
	)
})
