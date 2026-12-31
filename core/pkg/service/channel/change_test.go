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
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Change", func() {
	var (
		pressure = channel.Channel{
			RawKey:   1,
			DataType: telem.Int16T,
			Units:    map[channel.UnitKey]string{0: "psi"},
		}
		flow  = channel.Channel{RawKey: 2, DataType: telem.Int16T}
		typed = func(ch channel.Channel, dt telem.DataType) channel.Channel {
			ch.DataType = dt
			return ch
		}
		in = func(ch channel.Channel, text string) channel.Channel {
			GinkgoHelper()
			return MustSucceed(channel.SetUnitPayload{Unit: text}.Handle(ch))
		}
		labeled = func(ch channel.Channel, text string) channel.Channel {
			GinkgoHelper()
			return MustSucceed(channel.LabelUnit(ch, ch.Unit, text))
		}
	)

	DescribeTable("Should tell a move, a correction, and a new type apart",
		func(
			prev channel.Channel,
			next func(channel.Channel) channel.Channel,
			moves, corrects, retypes bool,
		) {
			c := channel.Change{Prev: prev, Next: next(prev)}
			Expect(c.Moves()).To(Equal(moves))
			Expect(c.Corrects()).To(Equal(corrects))
			Expect(c.Retypes(nil)).To(Equal(retypes))
		},
		Entry("the same channel", pressure, func(ch channel.Channel) channel.Channel {
			return ch
		}, false, false, false),
		Entry("the first unit", flow, func(ch channel.Channel) channel.Channel {
			return in(ch, "psi")
		}, false, false, false),
		// A program reads whole numbers as decimals once they convert.
		Entry("another unit", pressure, func(ch channel.Channel) channel.Channel {
			return in(ch, "bar")
		}, true, false, true),
		Entry("a corrected unit", pressure, func(ch channel.Channel) channel.Channel {
			return labeled(ch, "bar")
		}, false, true, false),
		Entry("a corrected unit and another one", pressure, func(
			ch channel.Channel,
		) channel.Channel {
			return in(labeled(ch, "bar"), "kPa")
		}, true, true, true),
		Entry("another data type", pressure, func(ch channel.Channel) channel.Channel {
			return typed(ch, telem.Float64T)
		}, false, false, true),
	)

	It("Should give no new type to a program that converts already", func() {
		bar := in(pressure, "bar")
		c := channel.Change{Prev: bar, Next: in(bar, "kPa")}
		Expect(c.Retypes([]channel.UnitUse{{Channel: pressure.Key()}})).To(BeFalse())
		Expect(c.Retypes(nil)).To(BeTrue())
	})

	Describe("Changes", func() {
		var c channel.Changes
		BeforeEach(func() {
			c = channel.Changes{{Prev: pressure, Next: in(pressure, "bar")}}.
				With(flow, typed(flow, telem.Float64T))
		})

		It("Should give the change of each channel by key", func() {
			Expect(c.Keys()).To(Equal([]channel.Key{pressure.Key(), flow.Key()}))
			Expect(MustBeOK(c.Of(flow.Key())).Next.DataType).To(Equal(telem.Float64T))
			_, ok := c.Of(3)
			Expect(ok).To(BeFalse())
		})

		It("Should join a later change of a channel to the first one", func() {
			got := c.With(typed(flow, telem.Float64T), typed(flow, telem.Float32T))
			Expect(got.Keys()).To(Equal(c.Keys()))
			Expect(MustBeOK(got.Of(flow.Key()))).To(Equal(channel.Change{
				Prev: flow, Next: typed(flow, telem.Float32T),
			}))
			By("Leaving the changes that it started from")
			Expect(MustBeOK(c.Of(flow.Key())).Next.DataType).To(Equal(telem.Float64T))
		})

		It("Should keep the unit of a program only for a channel that moves", func() {
			Expect(c.Uses(nil)).To(ConsistOf(
				channel.UnitUse{Channel: pressure.Key(), Unit: 0},
			))
		})
	})
})
