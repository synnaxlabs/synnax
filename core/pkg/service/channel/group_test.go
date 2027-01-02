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
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Group", Ordered, func() {
	var (
		x fixture
		g *group.Key
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		x = openFixture(ctx)
		g = x.folder(ctx, "Sensors", nil)
	})
	create := func(ctx context.Context, g *group.Key) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Handle:   UniqueChannelName(),
			DataType: telem.Float64T,
			Group:    g,
		}
		Expect(x.create(ctx, &ch)).To(Succeed())
		return ch
	}
	// createFree creates a free virtual channel with no index, as the output of a
	// calculation is.
	createFree := func(ctx context.Context, g *group.Key) channel.Channel {
		GinkgoHelper()
		ch := virtualIn(UniqueChannelName(), g)
		ch.RawKey = channel.FreeKey
		Expect(x.create(ctx, &ch)).To(Succeed())
		return x.stored(ctx, ch.Key())
	}
	deleteGroup := func(ctx context.Context, k group.Key) error {
		return x.writeGroups(ctx, func(w group.Writer) error {
			return w.Delete(ctx, k)
		})
	}

	It("Should create a channel in a group", func(ctx SpecContext) {
		Expect(x.stored(ctx, create(ctx, g).Key()).Group).To(Equal(g))
	})

	It(
		"Should delete a group once every free channel in it is deleted",
		func(ctx SpecContext) {
			calculations := x.folder(ctx, "Calculations", nil)
			a, b := createFree(ctx, calculations), createFree(ctx, calculations)
			Expect(x.db.WithTx(ctx, func(tx gorp.Tx) error {
				return Delete(ctx, x.svc, tx, a.Key(), b.Key())
			})).To(Succeed())
			Expect(deleteGroup(ctx, *calculations)).To(Succeed())
		},
	)

	It("Should delete a free channel by name", func(ctx SpecContext) {
		calc := createFree(ctx, nil)
		Expect(x.write(ctx, func(w channel.Writer) error {
			return w.DeleteManyByHandles(ctx, []string{calc.Handle}, false)
		})).To(Succeed())
		Expect(x.svc.NewRetrieve().
			Where(channel.MatchKeys(calc.Key())).
			Exists(ctx, x.db)).To(BeFalse())
	})

	It("Should reject a group that does not exist", func(ctx SpecContext) {
		Expect(x.createMany(ctx, channel.Channel{
			Handle:   UniqueChannelName(),
			DataType: telem.Float64T,
			Group:    new(uuid.New()),
		})).To(MatchError(ContainSubstring("does not exist")))
	})

	Describe("SetGroup", func() {
		It("Should move channels into a group and back out", func(ctx SpecContext) {
			a, b := create(ctx, nil), create(ctx, nil)
			Expect(x.move(ctx, g, a.Key(), b.Key())).To(Succeed())
			Expect(x.stored(ctx, a.Key()).Group).To(Equal(g))
			Expect(x.stored(ctx, b.Key()).Group).To(Equal(g))
			Expect(x.move(ctx, nil, a.Key())).To(Succeed())
			Expect(x.stored(ctx, a.Key()).Group).To(BeNil())
		})

		It("Should move a free channel that has no index", func(ctx SpecContext) {
			calc := createFree(ctx, nil)
			Expect(x.move(ctx, g, calc.Key())).To(Succeed())
			Expect(x.stored(ctx, calc.Key()).Group).To(Equal(g))
		})
	})

	It(
		"Should keep the stored group when a channel is created again",
		func(ctx SpecContext) {
			ch := create(ctx, g)
			again := channel.Channel{Handle: ch.Handle, DataType: ch.DataType, Group: g}
			Expect(x.create(ctx, &again, channel.RetrieveIfExists())).To(Succeed())
			Expect(again.Key()).To(Equal(ch.Key()))
			Expect(x.stored(ctx, ch.Key()).Group).To(Equal(g))
		},
	)

	It("Should filter channels by group", func(ctx SpecContext) {
		in, out := create(ctx, g), create(ctx, nil)
		both := channel.MatchKeys(in.Key(), out.Key())
		Expect(x.keysAt(ctx, x.db, channel.And(both, channel.MatchGroups(*g)))).
			To(ConsistOf(in.Key()))
		Expect(x.keysAt(ctx, x.db, channel.And(both, channel.MatchHasGroup(false)))).
			To(ConsistOf(out.Key()))
	})

	Describe("Within", func() {
		var top, mid, low, beside *group.Key
		BeforeEach(func(ctx SpecContext) {
			top = x.folder(ctx, UniqueChannelName(), nil)
			mid = x.folder(ctx, "mid", top)
			low = x.folder(ctx, "low", mid)
			beside = x.folder(ctx, "beside", top)
		})

		It("Should match the channels in a group and in every group under it", func(
			ctx SpecContext,
		) {
			inMid, inLow := create(ctx, mid), create(ctx, low)
			Expect(x.keysAt(ctx, x.db, channel.MatchWithin(*mid))).
				To(ConsistOf(inMid.Key(), inLow.Key()))
		})

		It("Should match the channels in a group with no group under it", func(
			ctx SpecContext,
		) {
			inLow := create(ctx, low)
			Expect(x.keysAt(ctx, x.db, channel.MatchWithin(*low))).
				To(ConsistOf(inLow.Key()))
		})

		It("Should leave out the channels beside and above a group", func(
			ctx SpecContext,
		) {
			create(ctx, top)
			create(ctx, beside)
			create(ctx, nil)
			inLow := create(ctx, low)
			Expect(x.keysAt(ctx, x.db, channel.MatchWithin(*mid))).
				To(ConsistOf(inLow.Key()))
		})

		It("Should match nothing for a key with no group", func(ctx SpecContext) {
			create(ctx, low)
			Expect(x.keysAt(ctx, x.db, channel.MatchWithin(uuid.New()))).To(BeEmpty())
		})

		It("Should not walk a group that Allow refuses", func(ctx SpecContext) {
			inTop, inMid, inLow := create(ctx, top), create(ctx, mid),
				create(ctx, low)
			allowed := func(id resource.ID) bool { return id != group.ResourceID(*mid) }
			within := func(key group.Key) []channel.Key {
				GinkgoHelper()
				var res []channel.Channel
				Expect(x.svc.NewRetrieve().
					Where(channel.MatchWithin(key)).
					Allow(allowed).
					Entries(&res).
					Exec(ctx, x.db)).To(Succeed())
				return channel.KeysFromChannels(res)
			}
			Expect(within(*top)).To(ConsistOf(inTop.Key()))
			Expect(within(*mid)).To(BeEmpty())
			Expect(within(*low)).To(ConsistOf(inLow.Key()))
			Expect(x.keysAt(ctx, x.db, channel.MatchWithin(*top))).
				To(ConsistOf(inTop.Key(), inMid.Key(), inLow.Key()))
		})

		Describe("CountWithin", func() {
			anything := func(resource.ID) bool { return true }
			count := func(
				ctx context.Context,
				allowed func(resource.ID) bool,
				keys ...group.Key,
			) []uint32 {
				GinkgoHelper()
				return MustSucceed(x.svc.CountWithin(ctx, x.db, allowed, keys...))
			}

			It(
				"Should count the channels of each group and of every group under it",
				func(
					ctx SpecContext,
				) {
					create(ctx, nil)
					create(ctx, top)
					create(ctx, mid)
					create(ctx, low)
					create(ctx, low)
					Expect(count(ctx, anything, *low, *top, *beside, *mid, *low)).
						To(Equal([]uint32{2, 4, 0, 3, 2}))
				},
			)

			It("Should count zero for a key with no group", func(ctx SpecContext) {
				create(ctx, low)
				Expect(count(ctx, anything, uuid.New(), *low)).To(Equal([]uint32{0, 1}))
			})

			It("Should return no count for no group", func(ctx SpecContext) {
				Expect(count(ctx, anything)).To(BeEmpty())
			})

			It("Should leave out a refused group and the groups under it", func(
				ctx SpecContext,
			) {
				create(ctx, top)
				create(ctx, mid)
				create(ctx, low)
				allowed := func(id resource.ID) bool {
					return id != group.ResourceID(*mid)
				}
				Expect(count(ctx, allowed, *top, *mid, *low)).
					To(Equal([]uint32{1, 0, 1}))
			})

			It("Should leave out a refused channel", func(ctx SpecContext) {
				create(ctx, low)
				refused := create(ctx, low)
				allowed := func(id resource.ID) bool {
					return id != channel.ResourceID(refused.Key())
				}
				Expect(count(ctx, allowed, *low, *top)).To(Equal([]uint32{1, 1}))
			})

			It("Should follow a move of a channel and of a group", func(
				ctx SpecContext,
			) {
				ch := create(ctx, low)
				Expect(x.move(ctx, beside, ch.Key())).To(Succeed())
				Expect(count(ctx, anything, *mid, *beside)).To(Equal([]uint32{0, 1}))
				create(ctx, low)
				Expect(x.writeGroups(ctx, func(w group.Writer) error {
					return w.SetParent(ctx, new(group.ResourceID(*beside)), *mid)
				})).To(Succeed())
				Expect(count(ctx, anything, *mid, *beside)).To(Equal([]uint32{1, 2}))
			})
		})

		It("Should match as a branch of an or", func(ctx SpecContext) {
			inLow, inBeside := create(ctx, low), create(ctx, beside)
			create(ctx, top)
			f := MustSucceed(channel.MatchWhere(channel.Where{Or: []channel.Where{
				{Within: []group.Key{*mid}},
				{Groups: []group.Key{*beside}},
			}}))
			Expect(x.keysAt(ctx, x.db, f)).To(ConsistOf(inLow.Key(), inBeside.Key()))
		})

		It("Should keep groups to the channels directly in a group", func(
			ctx SpecContext,
		) {
			inMid := create(ctx, mid)
			create(ctx, low)
			f := MustSucceed(channel.MatchWhere(channel.Where{
				Groups: []group.Key{*mid},
			}))
			Expect(x.keysAt(ctx, x.db, f)).To(ConsistOf(inMid.Key()))
		})

		It("Should see the groups and channels that a transaction staged", func(
			ctx SpecContext,
		) {
			tx := DeferClose(x.db.OpenTx())
			staged := group.Group{
				Name:   "staged",
				Scope:  resource.TypeChannel,
				Parent: new(group.ResourceID(*low)),
			}
			Expect(x.groups.NewWriter(tx).Create(ctx, &staged)).To(Succeed())
			ch := virtualIn(UniqueChannelName(), &staged.Key)
			Expect(x.svc.NewWriter(tx).Create(ctx, &ch)).To(Succeed())
			Expect(x.keysAt(ctx, tx, channel.MatchWithin(*mid))).
				To(ConsistOf(ch.Key()))
			Expect(x.keysAt(ctx, x.db, channel.MatchWithin(*mid))).To(BeEmpty())
		})
	})

	It("Should refuse to delete a group that holds a channel", func(ctx SpecContext) {
		full := x.folder(ctx, "Full", nil)
		create(ctx, full)
		Expect(deleteGroup(ctx, *full)).To(MatchError(
			ContainSubstring("cannot delete group Full because it is not empty"),
		))
	})
})
