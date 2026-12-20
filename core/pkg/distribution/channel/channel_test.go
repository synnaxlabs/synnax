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
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/telem"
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

var _ = Describe("Keys", func() {
	Describe("KeysFromChannels", func() {
		It("Should return a list of keys from a list of channels", func() {
			channels := []channel.Channel{
				{Leaseholder: 1, LocalKey: 1},
				{Leaseholder: 1, LocalKey: 2},
			}
			keys := channel.KeysFromChannels(channels)
			Expect(keys).To(Equal(channel.Keys{
				channel.NewKey(node.Key(1), 1),
				channel.NewKey(node.Key(1), 2),
			}))
		})
	})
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
		It("Should combine the leaseholder and local key into a channel key", func() {
			c := channel.Channel{Leaseholder: 1, LocalKey: 2}
			Expect(c.Key()).To(Equal(channel.NewKey(node.Key(1), 2)))
		})
	})
	Describe("Index", func() {
		It("Should return a zero key when the channel has no local index", func() {
			c := channel.Channel{Leaseholder: 1, LocalKey: 2}
			Expect(c.Index()).To(Equal(channel.Key(0)))
		})
		It(
			"Should return the index key built from the leaseholder and local index",
			func() {
				c := channel.Channel{Leaseholder: 1, LocalKey: 2, LocalIndex: 3}
				Expect(c.Index()).To(Equal(channel.NewKey(node.Key(1), 3)))
			},
		)
	})
	Describe("Lease", func() {
		It("Should return the channel's leaseholder", func() {
			c := channel.Channel{Leaseholder: 7}
			Expect(c.Lease()).To(Equal(node.Key(7)))
		})
	})
	Describe("String", func() {
		It("Should include the name and key when the channel is named", func() {
			c := channel.Channel{Name: "temp", LocalKey: 5}
			Expect(c.String()).To(Equal("[temp]<5>"))
		})
		It("Should include only the key when the channel is unnamed", func() {
			c := channel.Channel{LocalKey: 5}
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
			channel.Channel{Leaseholder: 1, LocalKey: 2, Virtual: true},
			true,
		),
		Entry(
			"a free virtual channel",
			channel.Channel{Leaseholder: node.KeyFree, LocalKey: 2, Virtual: true},
			false,
		),
		Entry("a stored channel", channel.Channel{Leaseholder: 1, LocalKey: 2}, false),
	)

	Describe("ToStorage", func() {
		It("Should map each channel to its storage representation", func() {
			c := channel.Channel{
				Name:        "sensor",
				LocalKey:    2,
				LocalIndex:  3,
				DataType:    telem.Float32T,
				IsIndex:     true,
				Concurrency: control.ConcurrencyShared,
			}
			Expect(channel.ToStorage([]channel.Channel{c})).To(Equal([]cesium.Channel{{
				Key:         cesium.ChannelKey(2),
				IsIndex:     true,
				DataType:    telem.Float32T,
				Index:       cesium.ChannelKey(3),
				Concurrency: cesium.Concurrency(control.ConcurrencyShared),
			}}))
		})
		It("Should leave out a virtual channel", func() {
			virtual := channel.Channel{
				Name:        "command",
				LocalKey:    3,
				Leaseholder: 1,
				DataType:    telem.Int64T,
				Virtual:     true,
			}
			Expect(channel.ToStorage([]channel.Channel{virtual})).To(BeEmpty())
		})
		It("Should leave out a free channel", func() {
			free := channel.Channel{
				Name:        "free_ch",
				LocalKey:    1,
				Leaseholder: node.KeyFree,
				DataType:    telem.Int64T,
				Virtual:     true,
			}
			leased := channel.Channel{
				Name:        "leased_ch",
				LocalKey:    2,
				Leaseholder: 1,
				DataType:    telem.Int64T,
			}
			stored := channel.ToStorage([]channel.Channel{free, leased})
			Expect(stored).To(HaveLen(1))
			Expect(stored[0].Key).To(Equal(uint32(leased.Key())))
		})
		It(
			"Should not mark a stored channel's storage registration as virtual",
			func() {
				ch := channel.Channel{
					Name:        "leased_ch",
					LocalKey:    1,
					Leaseholder: 1,
					DataType:    telem.Int64T,
				}
				Expect(
					channel.ToStorage([]channel.Channel{ch})[0].Virtual,
				).To(BeFalse())
			},
		)
	})
	Describe("StampedIndexes", func() {
		It("Should map each data channel with an index to its index", func() {
			Expect(channel.StampedIndexes([]channel.Channel{
				{Leaseholder: 1, LocalKey: 1, LocalIndex: 1, IsIndex: true},
				{Leaseholder: 1, LocalKey: 2, LocalIndex: 1},
				{Leaseholder: 1, LocalKey: 3, LocalIndex: 1},
				{Leaseholder: 1, LocalKey: 4, LocalIndex: 5},
			})).To(Equal(map[channel.Key]channel.Key{
				channel.NewKey(1, 2): channel.NewKey(1, 1),
				channel.NewKey(1, 3): channel.NewKey(1, 1),
				channel.NewKey(1, 4): channel.NewKey(1, 5),
			}))
		})
		DescribeTable(
			"Should leave out a channel that a writer does not stamp",
			func(ch channel.Channel) {
				Expect(channel.StampedIndexes([]channel.Channel{ch})).To(BeEmpty())
			},
			Entry(
				"an index channel",
				channel.Channel{
					Leaseholder: 1,
					LocalKey:    1,
					LocalIndex:  1,
					IsIndex:     true,
				},
			),
			Entry(
				"a data channel with no index",
				channel.Channel{Leaseholder: 1, LocalKey: 2},
			),
			Entry(
				"a leased virtual channel",
				channel.Channel{
					Leaseholder: 1,
					LocalKey:    3,
					LocalIndex:  1,
					Virtual:     true,
				},
			),
			Entry(
				"a free channel",
				channel.Channel{
					Leaseholder: node.KeyFree,
					LocalKey:    4,
					LocalIndex:  1,
					Virtual:     true,
				},
			),
		)
	})
})
