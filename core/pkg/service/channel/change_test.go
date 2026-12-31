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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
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
		changeTo = func(prev, next channel.Channel) channel.Change {
			c := channel.Change{Prev: prev, Next: next}
			c.Move, _ = channel.UnitMoveOf(prev, next)
			return c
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
		func(next func() channel.Channel, moves, corrects, retypes bool) {
			c := changeTo(pressure, next())
			Expect(c.Moves()).To(Equal(moves))
			Expect(c.Corrects()).To(Equal(corrects))
			Expect(c.Retypes(nil)).To(Equal(retypes))
		},
		Entry("the same channel", func() channel.Channel {
			return pressure
		}, false, false, false),
		// A program reads whole numbers as decimals once they convert.
		Entry("another unit for new samples", func() channel.Channel {
			return in(pressure, "bar")
		}, true, false, true),
		Entry("a corrected unit", func() channel.Channel {
			return labeled(pressure, "bar")
		}, false, true, false),
		Entry("another data type", func() channel.Channel {
			return typed(pressure, telem.Float64T)
		}, false, false, true),
	)

	It("Should give no new type to a program that converts already", func() {
		bar := in(pressure, "bar")
		c := changeTo(bar, in(bar, "kPa"))
		Expect(c.Retypes([]channel.UnitUse{{Channel: pressure.Key()}})).To(BeFalse())
		Expect(c.Retypes(nil)).To(BeTrue())
	})

	Describe("Changes", func() {
		changes := func() channel.Changes {
			GinkgoHelper()
			return channel.Changes{
				changeTo(pressure, in(pressure, "bar")),
				changeTo(flow, typed(flow, telem.Float64T)),
			}
		}

		It("Should give the change of each channel by key", func() {
			c := changes()
			Expect(c.Keys()).To(Equal([]channel.Key{pressure.Key(), flow.Key()}))
			Expect(MustBeOK(c.Of(flow.Key())).Next.DataType).To(Equal(telem.Float64T))
			_, ok := c.Of(3)
			Expect(ok).To(BeFalse())
		})

		It("Should keep the unit of a program only for a channel that moves", func() {
			Expect(changes().Uses(nil)).To(ConsistOf(
				channel.UnitUse{Channel: pressure.Key(), Unit: 0},
			))
		})
	})

	Describe("ChangesTo", func() {
		It("Should compare each channel with the stored one", func(ctx SpecContext) {
			chs := []channel.Channel{
				{
					Name:  UniqueChannelName(),
					Units: map[channel.UnitKey]string{0: "psi"},
				},
				{Name: UniqueChannelName()},
			}
			for i := range chs {
				chs[i].Virtual, chs[i].DataType = true, telem.Int16T
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).CreateMany(ctx, &chs)
			})).To(Succeed())
			unknown := channel.Channel{RawKey: 1 << 20, DataType: telem.Int16T}
			changes := MustSucceed(svc.ChangesTo(ctx, db,
				typed(chs[1], telem.Float64T), unknown, in(chs[0], "bar")))
			Expect(changes.Keys()).To(ConsistOf(chs[0].Key(), chs[1].Key()))
			moved := MustBeOK(changes.Of(chs[0].Key()))
			Expect(moved.Prev).To(Equal(chs[0]))
			Expect(moved.Next.UnitText()).To(Equal("bar"))
			Expect(moved.Moves()).To(BeTrue())
			retyped := MustBeOK(changes.Of(chs[1].Key()))
			Expect(retyped.Prev.DataType).To(Equal(telem.Int16T))
			Expect(retyped.Next.DataType).To(Equal(telem.Float64T))
			Expect(retyped.Moves()).To(BeFalse())
		})
	})
})
