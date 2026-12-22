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
	createIn := func(ctx SpecContext, name string, g *group.Key) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    g,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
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
		It("Should list each channel at the folder that it moves to", func(
			ctx SpecContext,
		) {
			to := folder(ctx)
			in := createIn(ctx, UniqueChannelName(), nil)
			out := createIn(ctx, UniqueChannelName(), folder(ctx))
			arrival := func(ch channel.Channel, parent group.Key) group.Arrival {
				return group.Arrival{
					Record: gorp.NewTarget("channel", ch.Key()),
					Scope:  resource.TypeChannel,
					Place:  group.Sibling{Parent: parent, Name: ch.Name},
				}
			}
			Expect(svc.Arrivals(
				ctx,
				db,
				map[channel.Key]*group.Key{in.Key(): to, out.Key(): nil},
			)).To(ConsistOf(arrival(in, *to), arrival(out, group.Key{})))
		})

		It("Should fail for a channel that does not exist", func(ctx SpecContext) {
			Expect(svc.Arrivals(
				ctx,
				db,
				map[channel.Key]*group.Key{distchannel.NewKey(1, 987654): nil},
			)).Error().To(MatchError(query.ErrNotFound))
		})
	})
})
