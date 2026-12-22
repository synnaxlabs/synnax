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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	dtestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("CheckMove", Ordered, ContinueOnFailure, func() {
	var (
		db     *gorp.DB
		groups *group.Service
		svc    *channel.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		dist := dtestutil.NewNode(ctx)
		db = dist.DB
		cfg, gs := serviceConfig(ctx, dist, dist.DB)
		groups = gs
		svc = MustOpen(channel.OpenService(ctx, cfg))
	})
	folderIn := func(ctx SpecContext, name string, parent *group.Key) *group.Key {
		GinkgoHelper()
		g := group.Group{Name: name, Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(group.ResourceID(*parent))
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groups.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		return &g.Key
	}
	folder := func(ctx SpecContext) *group.Key {
		GinkgoHelper()
		return folderIn(ctx, UniqueChannelName(), nil)
	}
	create := func(
		ctx SpecContext,
		ch channel.Channel,
		opts ...channel.CreateOption,
	) channel.Channel {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch, opts...)
		})).To(Succeed())
		return ch
	}
	createIn := func(ctx SpecContext, name string, g *group.Key) channel.Channel {
		GinkgoHelper()
		return create(ctx, channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    g,
		})
	}
	// createCalculated creates the output of a calculation, with a free index named
	// name_time beside it.
	createCalculated := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		return create(ctx, channel.Channel{
			Name:        name,
			DataType:    telem.Float32T,
			Virtual:     true,
			Leaseholder: node.KeyFree,
		}, channel.FreeIndex())
	}
	move := func(ctx context.Context, to *group.Key, keys ...channel.Key) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).SetGroup(ctx, to, keys...)
		})
	}
	check := func(ctx context.Context, to *group.Key, keys ...channel.Key) error {
		return svc.CheckMove(ctx, db, keys, to, nil)
	}

	It("Should return the error of the move for a name that a channel holds", func(
		ctx SpecContext,
	) {
		to, name := folder(ctx), UniqueChannelName()
		createIn(ctx, name, to)
		live := createIn(ctx, name, nil)
		refused := MatchError(
			"0.name: a channel named " + name + " already exists in the same group",
		)
		Expect(check(ctx, to, live.Key())).To(refused)
		Expect(move(ctx, to, live.Key())).To(refused)
	})

	It("Should return the error of the move for a name that a folder holds", func(
		ctx SpecContext,
	) {
		name := UniqueChannelName()
		folderIn(ctx, name, nil)
		live := createIn(ctx, name, folder(ctx))
		refused := MatchError("0.name: a group named " + name + " already exists")
		Expect(check(ctx, nil, live.Key())).To(refused)
		Expect(move(ctx, nil, live.Key())).To(refused)
	})

	It("Should refuse two channels of one name", func(ctx SpecContext) {
		to, name := folder(ctx), UniqueChannelName()
		a, b := createIn(ctx, name, nil), createIn(ctx, name, folder(ctx))
		refused := MatchError(
			"0.name: a channel named " + name + " already exists in the same group",
		)
		Expect(check(ctx, to, a.Key(), b.Key())).To(refused)
		Expect(move(ctx, to, a.Key(), b.Key())).To(refused)
	})

	It("Should refuse a name that the index of a calculated channel takes along", func(
		ctx SpecContext,
	) {
		to, name := folder(ctx), UniqueChannelName()
		createIn(ctx, name+"_time", to)
		calc := createCalculated(ctx, name)
		refused := MatchError(
			"0.name: a channel named " + name +
				"_time already exists in the same group",
		)
		Expect(check(ctx, to, calc.Key())).To(refused)
		Expect(move(ctx, to, calc.Key())).To(refused)
	})

	It("Should accept the path of a free index that the move deletes", func(
		ctx SpecContext,
	) {
		to, name := folder(ctx), UniqueChannelName()
		create(ctx, channel.Channel{
			Name:        name + "_time",
			Group:       to,
			DataType:    telem.TimestampT,
			IsIndex:     true,
			Virtual:     true,
			Leaseholder: node.KeyFree,
		})
		calc := createCalculated(ctx, name)
		Expect(check(ctx, to, calc.Key())).To(Succeed())
		Expect(move(ctx, to, calc.Key())).To(Succeed())
	})

	It("Should accept a free name, and a channel that is in the folder", func(
		ctx SpecContext,
	) {
		to := folder(ctx)
		there := createIn(ctx, UniqueChannelName(), to)
		live := createIn(ctx, UniqueChannelName(), nil)
		Expect(check(ctx, to, there.Key(), live.Key())).To(Succeed())
		Expect(move(ctx, to, there.Key(), live.Key())).To(Succeed())
	})

	It("Should ask allowed for the holder, and pass over a hidden one", func(
		ctx SpecContext,
	) {
		to, name := folder(ctx), UniqueChannelName()
		holder := createIn(ctx, name, to)
		live := createIn(ctx, name, nil)
		var asked []resource.ID
		Expect(svc.CheckMove(ctx, db, []channel.Key{live.Key()}, to, func(
			id resource.ID,
		) (bool, error) {
			asked = append(asked, id)
			return false, nil
		})).To(Succeed())
		Expect(asked).To(Equal([]resource.ID{channel.ResourceID(holder.Key())}))
	})

	It("Should return the error of allowed", func(ctx SpecContext) {
		to, name := folder(ctx), UniqueChannelName()
		createIn(ctx, name, to)
		live := createIn(ctx, name, nil)
		failed := errors.New("access check failed")
		Expect(svc.CheckMove(ctx, db, []channel.Key{live.Key()}, to, func(
			resource.ID,
		) (bool, error) {
			return false, failed
		})).To(MatchError(failed))
	})

	It("Should fail for a channel that does not exist", func(ctx SpecContext) {
		Expect(check(ctx, folder(ctx), distchannel.NewKey(1, 987654))).
			To(MatchError(query.ErrNotFound))
	})

	Describe("Arrivals", func() {
		It("Should list a channel and the index that it takes along, and the free "+
			"index that the move deletes", func(ctx SpecContext) {
			to, name := folder(ctx), UniqueChannelName()
			free := create(ctx, channel.Channel{
				Name:        name + "_time",
				Group:       to,
				DataType:    telem.TimestampT,
				IsIndex:     true,
				Virtual:     true,
				Leaseholder: node.KeyFree,
			})
			calc := createCalculated(ctx, name)
			arrivals, gone := MustSucceed2(svc.Arrivals(
				ctx,
				db,
				map[channel.Key]*group.Key{calc.Key(): to},
			))
			arrival := func(k channel.Key, name string) group.Arrival {
				return group.Arrival{
					Record: gorp.NewTarget("channel", k),
					Scope:  resource.TypeChannel,
					Place:  group.Sibling{Parent: *to, Name: name},
				}
			}
			Expect(arrivals).To(ConsistOf(
				arrival(calc.Key(), name),
				arrival(calc.Index(), name+"_time"),
			))
			Expect(gone.Slice()).To(ConsistOf(gorp.NewTarget("channel", free.Key())))
		})

		It("Should put a channel that leaves every folder at the top", func(
			ctx SpecContext,
		) {
			ch := createIn(ctx, UniqueChannelName(), folder(ctx))
			arrivals, gone := MustSucceed2(svc.Arrivals(
				ctx,
				db,
				map[channel.Key]*group.Key{ch.Key(): nil},
			))
			Expect(arrivals).To(HaveLen(1))
			Expect(arrivals[0].Place).To(Equal(group.Sibling{Name: ch.Name}))
			Expect(gone).To(BeEmpty())
		})

		It("Should fail for a channel that does not exist", func(ctx SpecContext) {
			_, _, err := svc.Arrivals(
				ctx,
				db,
				map[channel.Key]*group.Key{distchannel.NewKey(1, 987654): nil},
			)
			Expect(err).To(MatchError(query.ErrNotFound))
		})
	})
})
