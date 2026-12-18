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
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Group", Ordered, func() {
	var (
		db       *gorp.DB
		groupSvc *group.Service
		svc      *channel.Service
		g        group.Group
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		cfg, gs := serviceConfig(ctx, node, node.DB)
		groupSvc = gs
		svc = MustOpen(channel.OpenService(ctx, cfg))
		g = MustSucceed(groupSvc.CreateOrRetrieve(ctx, "Sensors", resource.TypeChannel))
	})
	create := func(ctx context.Context, grp *group.Key) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
			Group:    grp,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	retrieve := func(ctx context.Context, key channel.Key) channel.Channel {
		GinkgoHelper()
		var ch channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(key)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		return ch
	}

	It("Should create a channel in a group", func(ctx SpecContext) {
		ch := create(ctx, &g.Key)
		Expect(retrieve(ctx, ch.Key()).Group).To(Equal(&g.Key))
	})

	// createFree creates a free virtual channel with a free index, as the output of a
	// calculation is.
	createFree := func(
		ctx context.Context,
		name string,
		grp *group.Key,
	) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:        name,
			DataType:    telem.Float32T,
			Virtual:     true,
			Leaseholder: node.KeyFree,
			Group:       grp,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch, channel.FreeIndex())
		})).To(Succeed())
		return retrieve(ctx, ch.Key())
	}

	It(
		"Should create the index of a free channel in its group",
		func(ctx SpecContext) {
			calc := createFree(ctx, UniqueChannelName(), &g.Key)
			calcIdx := retrieve(ctx, calc.Index())
			Expect(calcIdx.IsIndex).To(BeTrue())
			Expect(calcIdx.Group).To(Equal(&g.Key))
		},
	)

	createOrphan := func(ctx SpecContext, name string, folder *group.Key) channel.Key {
		GinkgoHelper()
		orphan := channel.Channel{
			Name:        name + "_time",
			DataType:    telem.TimestampT,
			IsIndex:     true,
			Virtual:     true,
			Leaseholder: node.KeyFree,
			Group:       folder,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &orphan)
		})).To(Succeed())
		return orphan.Key()
	}

	It("Should adopt an index in the folder of its free channel", func(
		ctx SpecContext,
	) {
		name := UniqueChannelName()
		orphan := createOrphan(ctx, name, &g.Key)
		Expect(createFree(ctx, name, &g.Key).Index()).To(Equal(orphan))
	})

	It("Should not adopt an index in another folder", func(ctx SpecContext) {
		name := UniqueChannelName()
		orphan := createOrphan(ctx, name, nil)
		calc := createFree(ctx, name, &g.Key)
		Expect(calc.Index()).ToNot(Equal(orphan))
		Expect(retrieve(ctx, calc.Index()).Group).To(Equal(&g.Key))
		Expect(retrieve(ctx, orphan).Group).To(BeNil())
	})

	It("Should delete a free index of the name in the folder that a free channel "+
		"moves to", func(ctx SpecContext) {
		name := UniqueChannelName()
		calc := createFree(ctx, name, nil)
		orphan := createOrphan(ctx, name, &g.Key)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).SetGroup(ctx, &g.Key, calc.Key())
		})).To(Succeed())
		Expect(retrieve(ctx, calc.Key()).Index()).To(Equal(calc.Index()))
		Expect(retrieve(ctx, calc.Index()).Group).To(Equal(&g.Key))
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(orphan)).
			Exists(ctx, db)).To(BeFalse())
	})

	It("Should keep the index of a renamed free channel in the folder that a free "+
		"channel of its old name moves to", func(ctx SpecContext) {
		name := UniqueChannelName()
		renamed := createFree(ctx, name, &g.Key)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).
				Rename(ctx, renamed.Key(), UniqueChannelName(), false)
		})).To(Succeed())
		calc := createFree(ctx, name, nil)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).SetGroup(ctx, &g.Key, calc.Key())
		})).To(MatchError(ContainSubstring(name + "_time")))
		Expect(retrieve(ctx, renamed.Index()).Group).To(Equal(&g.Key))
	})

	It(
		"Should refuse a free index whose name a folder holds before any write",
		func(ctx SpecContext) {
			name := UniqueChannelName()
			folder := group.Group{Name: name + "_time", Scope: resource.TypeChannel}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Create(ctx, &folder)
			})).To(Succeed())
			ch := channel.Channel{
				Name:        name,
				DataType:    telem.Float32T,
				Virtual:     true,
				Leaseholder: node.KeyFree,
			}
			var written bool
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				err := svc.NewWriter(tx).Create(ctx, &ch, channel.FreeIndex())
				written = MustSucceed(svc.NewRetrieve().
					Where(channel.MatchNames(name)).
					Exists(ctx, tx))
				return err
			})).To(SatisfyAll(
				MatchError(fmt.Sprintf(
					"0.name: a group named '%s_time' already exists at the top level",
					name,
				)),
				WithTransform(func(err error) bool {
					return errors.Is(err, channel.ErrIndexTaken)
				}, BeTrue()),
			))
			Expect(written).To(BeFalse())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Delete(ctx, folder.Key)
			})).To(Succeed())
		},
	)

	It(
		"Should refuse a free index whose name a folder holds in its group",
		func(ctx SpecContext) {
			name := UniqueChannelName()
			orphan := channel.Channel{
				Name:        name + "_time",
				DataType:    telem.TimestampT,
				IsIndex:     true,
				Virtual:     true,
				Leaseholder: node.KeyFree,
			}
			folder := group.Group{
				Name:   name + "_time",
				Scope:  resource.TypeChannel,
				Parent: new(group.ResourceID(g.Key)),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := svc.NewWriter(tx).Create(ctx, &orphan); err != nil {
					return err
				}
				return groupSvc.NewWriter(tx).Create(ctx, &folder)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return groupSvc.NewWriter(tx).Delete(ctx, folder.Key)
				})).To(Succeed())
			})
			ch := channel.Channel{
				Name:        name,
				DataType:    telem.Float32T,
				Virtual:     true,
				Leaseholder: node.KeyFree,
				Group:       &g.Key,
			}
			var written bool
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				err := svc.NewWriter(tx).Create(ctx, &ch, channel.FreeIndex())
				written = MustSucceed(svc.NewRetrieve().
					Where(channel.MatchNames(name)).
					Exists(ctx, tx))
				return err
			})).To(SatisfyAll(
				MatchError(fmt.Sprintf(
					"0.name: a group named '%s_time' already exists in the same group",
					name,
				)),
				WithTransform(func(err error) bool {
					return errors.Is(err, channel.ErrIndexTaken)
				}, BeTrue()),
			))
			Expect(written).To(BeFalse())
		},
	)

	It(
		"Should delete a group once every free channel in it is deleted",
		func(ctx SpecContext) {
			grp := group.Group{Name: "Calculations", Scope: resource.TypeChannel}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Create(ctx, &grp)
			})).To(Succeed())
			a := createFree(ctx, UniqueChannelName(), &grp.Key)
			b := createFree(ctx, UniqueChannelName(), &grp.Key)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return Delete(ctx, svc, tx, a.Key(), b.Key())
			})).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(channel.MatchKeys(a.Index(), b.Index())).
				Exists(ctx, db)).To(BeFalse())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Delete(ctx, grp.Key)
			})).To(Succeed())
		},
	)

	It(
		"Should delete the index of a free channel deleted by name",
		func(ctx SpecContext) {
			calc := createFree(ctx, UniqueChannelName(), nil)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					DeleteManyByNames(ctx, []string{calc.Name}, false)
			})).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(channel.MatchKeys(calc.Key(), calc.Index())).
				Exists(ctx, db)).To(BeFalse())
		},
	)

	shareIndex := func(ctx context.Context, calc channel.Channel) channel.Channel {
		GinkgoHelper()
		data := channel.Channel{
			Name:        UniqueChannelName(),
			DataType:    telem.Float32T,
			Virtual:     true,
			Leaseholder: node.KeyFree,
			LocalIndex:  calc.LocalIndex,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &data)
		})).To(Succeed())
		Expect(data.Index()).To(Equal(calc.Index()))
		return data
	}

	DescribeTable(
		"Should keep the index of a deleted free channel that another uses",
		func(
			ctx SpecContext,
			del func(context.Context, channel.Writer, channel.Channel) error,
		) {
			calc := createFree(ctx, UniqueChannelName(), nil)
			shareIndex(ctx, calc)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return del(ctx, svc.NewWriter(tx), calc)
			})).To(Succeed())
			Expect(svc.NewRetrieve().
				Where(channel.MatchKeys(calc.Index())).
				Exists(ctx, db)).To(BeTrue())
		},
		Entry(
			"by key",
			func(ctx context.Context, w channel.Writer, c channel.Channel) error {
				return w.Delete(ctx, c.Key(), false)
			},
		),
		Entry(
			"by name",
			func(ctx context.Context, w channel.Writer, c channel.Channel) error {
				return w.DeleteManyByNames(ctx, []string{c.Name}, false)
			},
		),
	)

	It(
		"Should leave a shared index in place when its free channel moves",
		func(ctx SpecContext) {
			calc := createFree(ctx, UniqueChannelName(), nil)
			shareIndex(ctx, calc)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).SetGroup(ctx, &g.Key, calc.Key())
			})).To(Succeed())
			Expect(retrieve(ctx, calc.Key()).Group).To(Equal(&g.Key))
			Expect(retrieve(ctx, calc.Index()).Group).To(BeNil())
		},
	)

	It("Should reject a group that does not exist", func(ctx SpecContext) {
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
			Group:    new(uuid.New()),
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(MatchError(ContainSubstring("does not exist")))
	})

	Describe("SetGroup", func() {
		It("Should move channels into a group and back out", func(ctx SpecContext) {
			a, b := create(ctx, nil), create(ctx, nil)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).SetGroup(ctx, &g.Key, a.Key(), b.Key())
			})).To(Succeed())
			Expect(retrieve(ctx, a.Key()).Group).To(Equal(&g.Key))
			Expect(retrieve(ctx, b.Key()).Group).To(Equal(&g.Key))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).SetGroup(ctx, nil, a.Key())
			})).To(Succeed())
			Expect(retrieve(ctx, a.Key()).Group).To(BeNil())
		})

		It(
			"Should move the index of a free channel with it",
			func(ctx SpecContext) {
				calc := createFree(ctx, UniqueChannelName(), nil)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).SetGroup(ctx, &g.Key, calc.Key())
				})).To(Succeed())
				Expect(retrieve(ctx, calc.Index()).Group).To(Equal(&g.Key))
			},
		)

		It(
			"Should move a free channel that has no index",
			func(ctx SpecContext) {
				calc := createFree(ctx, UniqueChannelName(), nil)
				calc.LocalIndex = 0
				Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).
					Set(ctx, &calc)).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).SetGroup(ctx, &g.Key, calc.Key())
				})).To(Succeed())
				Expect(retrieve(ctx, calc.Key()).Group).To(Equal(&g.Key))
			},
		)
	})

	It(
		"Should keep the stored group when a channel is created again",
		func(ctx SpecContext) {
			ch := create(ctx, &g.Key)
			again := channel.Channel{
				Name:     ch.Name,
				DataType: ch.DataType,
				IsIndex:  true,
				Group:    &g.Key,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Create(ctx, &again, channel.RetrieveIfNameExists())
			})).To(Succeed())
			Expect(again.Key()).To(Equal(ch.Key()))
			Expect(retrieve(ctx, ch.Key()).Group).To(Equal(&g.Key))
		},
	)

	It("Should filter channels by group", func(ctx SpecContext) {
		in, out := create(ctx, &g.Key), create(ctx, nil)
		var grouped, ungrouped []channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(in.Key(), out.Key())).
			Where(channel.MatchGroups(g.Key)).
			Entries(&grouped).
			Exec(ctx, db)).To(Succeed())
		Expect(channel.KeysFromChannels(grouped)).To(ConsistOf(in.Key()))
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(in.Key(), out.Key())).
			Where(channel.MatchHasGroup(false)).
			Entries(&ungrouped).
			Exec(ctx, db)).To(Succeed())
		Expect(channel.KeysFromChannels(ungrouped)).To(ConsistOf(out.Key()))
	})

	Describe("Within", func() {
		var top, mid, low, beside group.Group
		child := func(ctx SpecContext, name string, parent *group.Group) group.Group {
			GinkgoHelper()
			c := group.Group{Name: name, Scope: resource.TypeChannel}
			if parent != nil {
				c.Parent = new(parent.ResourceID())
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return groupSvc.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
			return c
		}
		keysOf := func(ctx SpecContext, f channel.Filter) []channel.Key {
			GinkgoHelper()
			var res []channel.Channel
			Expect(svc.NewRetrieve().Where(f).Entries(&res).Exec(ctx, db)).
				To(Succeed())
			return channel.KeysFromChannels(res)
		}
		BeforeEach(func(ctx SpecContext) {
			top = child(ctx, UniqueChannelName(), nil)
			mid = child(ctx, "mid", &top)
			low = child(ctx, "low", &mid)
			beside = child(ctx, "beside", &top)
		})

		It("Should match the channels in a group and in every group under it", func(
			ctx SpecContext,
		) {
			inMid, inLow := create(ctx, &mid.Key), create(ctx, &low.Key)
			Expect(keysOf(ctx, channel.MatchWithin(mid.Key))).
				To(ConsistOf(inMid.Key(), inLow.Key()))
		})

		It("Should match the channels in a group with no group under it", func(
			ctx SpecContext,
		) {
			inLow := create(ctx, &low.Key)
			Expect(keysOf(ctx, channel.MatchWithin(low.Key))).
				To(ConsistOf(inLow.Key()))
		})

		It("Should leave out the channels beside and above a group", func(
			ctx SpecContext,
		) {
			create(ctx, &top.Key)
			create(ctx, &beside.Key)
			create(ctx, nil)
			inLow := create(ctx, &low.Key)
			Expect(keysOf(ctx, channel.MatchWithin(mid.Key))).
				To(ConsistOf(inLow.Key()))
		})

		It("Should match nothing for a key with no group", func(ctx SpecContext) {
			create(ctx, &low.Key)
			Expect(keysOf(ctx, channel.MatchWithin(uuid.New()))).To(BeEmpty())
		})

		It("Should not walk a group that AllowFolders refuses", func(ctx SpecContext) {
			inTop, inMid, inLow := create(ctx, &top.Key), create(ctx, &mid.Key),
				create(ctx, &low.Key)
			allowed := func(id resource.ID) bool { return id != mid.ResourceID() }
			within := func(key group.Key) []channel.Key {
				GinkgoHelper()
				var res []channel.Channel
				Expect(svc.NewRetrieve().
					Where(channel.MatchWithin(key)).
					AllowFolders(allowed).
					Entries(&res).
					Exec(ctx, db)).To(Succeed())
				return channel.KeysFromChannels(res)
			}
			Expect(within(top.Key)).To(ConsistOf(inTop.Key()))
			Expect(within(mid.Key)).To(BeEmpty())
			Expect(within(low.Key)).To(ConsistOf(inLow.Key()))
			Expect(keysOf(ctx, channel.MatchWithin(top.Key))).
				To(ConsistOf(inTop.Key(), inMid.Key(), inLow.Key()))
		})

		It("Should match as a branch of an or", func(ctx SpecContext) {
			inLow, inBeside := create(ctx, &low.Key), create(ctx, &beside.Key)
			create(ctx, &top.Key)
			f := MustSucceed(channel.MatchWhere(channel.Where{Or: []channel.Where{
				{Within: []group.Key{mid.Key}},
				{Groups: []group.Key{beside.Key}},
			}}))
			Expect(keysOf(ctx, f)).To(ConsistOf(inLow.Key(), inBeside.Key()))
		})

		It("Should keep groups to the channels directly in a group", func(
			ctx SpecContext,
		) {
			inMid := create(ctx, &mid.Key)
			create(ctx, &low.Key)
			f := MustSucceed(channel.MatchWhere(channel.Where{
				Groups: []group.Key{mid.Key},
			}))
			Expect(keysOf(ctx, f)).To(ConsistOf(inMid.Key()))
		})

		It("Should see the groups and channels that a transaction staged", func(
			ctx SpecContext,
		) {
			tx := DeferClose(db.OpenTx())
			staged := group.Group{
				Name:   "staged",
				Scope:  resource.TypeChannel,
				Parent: new(low.ResourceID()),
			}
			Expect(groupSvc.NewWriter(tx).Create(ctx, &staged)).To(Succeed())
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.TimestampT,
				IsIndex:  true,
				Group:    &staged.Key,
			}
			Expect(svc.NewWriter(tx).Create(ctx, &ch)).To(Succeed())
			var res []channel.Channel
			Expect(svc.NewRetrieve().
				Where(channel.MatchWithin(mid.Key)).
				Entries(&res).
				Exec(ctx, tx)).To(Succeed())
			Expect(channel.KeysFromChannels(res)).To(ConsistOf(ch.Key()))
			Expect(keysOf(ctx, channel.MatchWithin(mid.Key))).To(BeEmpty())
		})
	})

	It("Should refuse to delete a group that holds a channel", func(ctx SpecContext) {
		full := MustSucceed(
			groupSvc.CreateOrRetrieve(ctx, "Full", resource.TypeChannel),
		)
		create(ctx, &full.Key)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Delete(ctx, full.Key)
		})).To(MatchError(
			ContainSubstring("cannot delete group Full because it is not empty"),
		))
	})
})
