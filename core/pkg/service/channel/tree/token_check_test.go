// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tree_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Tree edit token checks", Ordered, ContinueOnFailure, func() {
	var (
		db       *gorp.DB
		channels *channel.Service
		groups   *group.Service
		svc      *tree.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		groups = MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        db,
			NameRules: NameRules(),
			DeleteMembers: map[resource.Type]group.DeleteMembers{
				resource.TypeChannel: func(
					ctx context.Context,
					tx gorp.Tx,
					folders []group.Key,
				) error {
					return channels.NewWriter(tx).DeleteTombstones(ctx, folders...)
				},
			},
		}))
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		channels = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			Framer:  node.Framer,
			TS:      node.Storage.TS,
			DB:      db,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
			Group:   groups,
		}))
		svc = MustSucceed(tree.OpenService(ctx, tree.ServiceConfig{
			Channel:     channels,
			Group:       groups,
			RecordOf:    recordOf,
			DB:          db,
			TextHolders: map[resource.Type]tree.TextHolder{},
		}))
	})

	write := func(ctx SpecContext, f func(tx gorp.Tx) error) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, f)).To(Succeed())
	}
	createFolder := func(ctx SpecContext, parent *group.Group) group.Group {
		GinkgoHelper()
		g := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		if parent != nil {
			g.Parent = new(parent.ResourceID())
		}
		write(
			ctx,
			func(tx gorp.Tx) error { return groups.NewWriter(tx).Create(ctx, &g) },
		)
		return g
	}
	createChannel := func(ctx SpecContext, g *group.Group) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		if g != nil {
			ch.Group = &g.Key
		}
		write(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
		})
		return ch
	}
	renameFolder := func(ctx SpecContext, k group.Key, name string) {
		GinkgoHelper()
		write(ctx, func(tx gorp.Tx) error {
			return groups.NewWriter(tx).Rename(ctx, k, name)
		})
	}
	renameChannel := func(ctx SpecContext, k channel.Key, name string) {
		GinkgoHelper()
		write(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Rename(ctx, k, name, false)
		})
	}
	// moveFolder moves the folder k into parent, or to the top for nil.
	moveFolder := func(ctx SpecContext, k group.Key, parent *group.Group) {
		GinkgoHelper()
		var to *resource.ID
		if parent != nil {
			to = new(parent.ResourceID())
		}
		write(ctx, func(tx gorp.Tx) error {
			return groups.NewWriter(tx).SetParent(ctx, to, k)
		})
	}
	takeOut := func(ctx SpecContext, k channel.Key) {
		GinkgoHelper()
		write(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).SetGroup(ctx, nil, k)
		})
	}
	inTx := func(ctx SpecContext, f func(tx gorp.Tx) (impact.Plan, error)) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := f(tx)
			return err
		})
	}

	// edit is a tree edit of records in one folder, with what another viewer does to
	// them.
	type edit struct {
		plan  func(ctx SpecContext) impact.Plan
		apply func(ctx SpecContext, token string) error
		// rename renames the record at i, as another viewer does.
		rename func(ctx SpecContext, i int, name string)
		// names holds the name of each record when the kind creates it.
		names []string
	}
	// kind creates n records in the folder under and returns their edit.
	type kind func(ctx SpecContext, under *group.Group, n int) edit

	channelEdit := func(
		ctx SpecContext,
		under *group.Group,
		n int,
	) ([]channel.Key, edit) {
		GinkgoHelper()
		keys := make([]channel.Key, n)
		names := make([]string, n)
		for i := range n {
			ch := createChannel(ctx, under)
			keys[i], names[i] = ch.Key(), ch.Name
		}
		return keys, edit{
			rename: func(ctx SpecContext, i int, name string) {
				GinkgoHelper()
				renameChannel(ctx, keys[i], name)
			},
			names: names,
		}
	}
	folderEdit := func(ctx SpecContext, under *group.Group, n int) ([]group.Key, edit) {
		GinkgoHelper()
		keys := make([]group.Key, n)
		names := make([]string, n)
		for i := range n {
			g := createFolder(ctx, under)
			keys[i], names[i] = g.Key, g.Name
		}
		return keys, edit{
			rename: func(ctx SpecContext, i int, name string) {
				GinkgoHelper()
				renameFolder(ctx, keys[i], name)
			},
			names: names,
		}
	}

	var moveChannels kind = func(ctx SpecContext, under *group.Group, n int) edit {
		GinkgoHelper()
		to := createFolder(ctx, nil)
		keys, e := channelEdit(ctx, under, n)
		e.plan = func(ctx SpecContext) impact.Plan {
			GinkgoHelper()
			return MustSucceed(
				svc.PlanMove(ctx, db, keys, &to.Key, nil, impact.PlanOptions{}),
			)
		}
		e.apply = func(ctx SpecContext, token string) error {
			return inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
				return svc.ApplyMove(ctx, tx, keys, &to.Key, nil, impact.ApplyOptions{
					Token: token,
				})
			})
		}
		return e
	}
	var renameChannels kind = func(ctx SpecContext, under *group.Group, n int) edit {
		GinkgoHelper()
		keys, e := channelEdit(ctx, under, n)
		name := UniqueChannelName()
		e.plan = func(ctx SpecContext) impact.Plan {
			GinkgoHelper()
			return MustSucceed(svc.PlanRename(
				ctx,
				db,
				keys[0],
				name,
				nil,
				impact.PlanOptions{},
			))
		}
		e.apply = func(ctx SpecContext, token string) error {
			return inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
				return svc.ApplyRename(ctx, tx, keys[0], name, nil, impact.ApplyOptions{
					Token: token,
				})
			})
		}
		return e
	}
	var renameGroups kind = func(ctx SpecContext, under *group.Group, n int) edit {
		GinkgoHelper()
		keys, e := folderEdit(ctx, under, n)
		name := UniqueChannelName()
		e.plan = func(ctx SpecContext) impact.Plan {
			GinkgoHelper()
			return MustSucceed(svc.PlanRenameGroup(
				ctx,
				db,
				keys[0],
				name,
				nil,
				impact.PlanOptions{},
			))
		}
		e.apply = func(ctx SpecContext, token string) error {
			return inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
				return svc.ApplyRenameGroup(
					ctx,
					tx,
					keys[0],
					name,
					nil,
					impact.ApplyOptions{Token: token},
				)
			})
		}
		return e
	}
	var moveGroups kind = func(ctx SpecContext, under *group.Group, n int) edit {
		GinkgoHelper()
		to := createFolder(ctx, nil)
		keys, e := folderEdit(ctx, under, n)
		e.plan = func(ctx SpecContext) impact.Plan {
			GinkgoHelper()
			return MustSucceed(svc.PlanMoveGroups(
				ctx,
				db,
				keys,
				&to.Key,
				nil,
				impact.PlanOptions{},
			))
		}
		e.apply = func(ctx SpecContext, token string) error {
			return inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
				return svc.ApplyMoveGroups(
					ctx,
					tx,
					keys,
					&to.Key,
					nil,
					impact.ApplyOptions{Token: token},
				)
			})
		}
		return e
	}
	var ungroupGroups kind = func(ctx SpecContext, under *group.Group, n int) edit {
		GinkgoHelper()
		keys, e := folderEdit(ctx, under, n)
		e.plan = func(ctx SpecContext) impact.Plan {
			GinkgoHelper()
			return MustSucceed(svc.PlanUngroup(ctx, db, keys, nil, nil))
		}
		e.apply = func(ctx SpecContext, token string) error {
			return inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
				return svc.ApplyUngroup(ctx, tx, keys, nil, nil, token)
			})
		}
		return e
	}
	var deleteGroups kind = func(ctx SpecContext, under *group.Group, n int) edit {
		GinkgoHelper()
		keys, e := folderEdit(ctx, under, n)
		e.plan = func(ctx SpecContext) impact.Plan {
			GinkgoHelper()
			return MustSucceed(svc.PlanDelete(ctx, db, keys))
		}
		e.apply = func(ctx SpecContext, token string) error {
			return inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
				return svc.ApplyDelete(ctx, tx, keys, token)
			})
		}
		return e
	}

	// expectStale expects the apply of e with the token of planned to fail with the
	// plan as it is now.
	expectStale := func(ctx SpecContext, e edit, planned impact.Plan) {
		GinkgoHelper()
		err := e.apply(ctx, planned.Token)
		changed := MustBeOk(errors.AsType[impact.PlanChangedError](err))
		Expect(changed.Plan.Token).ToNot(Equal(planned.Token))
		Expect(changed.Plan).To(Equal(e.plan(ctx)))
	}
	// expectFresh expects the plan of e to keep the token of planned, and its apply
	// with that token to succeed.
	expectFresh := func(ctx SpecContext, e edit, planned impact.Plan) {
		GinkgoHelper()
		Expect(e.plan(ctx).Token).To(Equal(planned.Token))
		Expect(e.apply(ctx, planned.Token)).To(Succeed())
	}

	DescribeTable("Should fail with the plan as it is now when another viewer renames "+
		"a folder two levels above a record",
		func(ctx SpecContext, k kind) {
			top := createFolder(ctx, nil)
			middle := createFolder(ctx, &top)
			e := k(ctx, &middle, 1)
			planned := e.plan(ctx)
			renameFolder(ctx, top.Key, UniqueChannelName())
			expectStale(ctx, e, planned)
		},
		Entry("move_channels", moveChannels),
		Entry("rename_channel", renameChannels),
		Entry("rename_group", renameGroups),
		Entry("move_groups", moveGroups),
		Entry("ungroup_groups", ungroupGroups),
		Entry("delete_groups", deleteGroups),
	)

	DescribeTable("Should fail with the plan as it is now when another viewer moves "+
		"the folder of a record into another folder",
		func(ctx SpecContext, k kind) {
			f := createFolder(ctx, nil)
			e := k(ctx, &f, 1)
			other := createFolder(ctx, nil)
			planned := e.plan(ctx)
			moveFolder(ctx, f.Key, &other)
			expectStale(ctx, e, planned)
		},
		Entry("move_channels", moveChannels),
		Entry("rename_channel", renameChannels),
		Entry("rename_group", renameGroups),
		Entry("move_groups", moveGroups),
		Entry("ungroup_groups", ungroupGroups),
		Entry("delete_groups", deleteGroups),
	)

	DescribeTable("Should apply with the old token when another viewer renames a "+
		"record and back",
		func(ctx SpecContext, k kind) {
			f := createFolder(ctx, nil)
			e := k(ctx, &f, 1)
			planned := e.plan(ctx)
			e.rename(ctx, 0, UniqueChannelName())
			e.rename(ctx, 0, e.names[0])
			expectFresh(ctx, e, planned)
		},
		Entry("move_channels", moveChannels),
		Entry("rename_channel", renameChannels),
		Entry("rename_group", renameGroups),
		Entry("move_groups", moveGroups),
		Entry("ungroup_groups", ungroupGroups),
		Entry("delete_groups", deleteGroups),
	)

	DescribeTable("Should apply with the old token when another viewer moves only "+
		"the siblings of a record",
		func(ctx SpecContext, k kind) {
			f := createFolder(ctx, nil)
			e := k(ctx, &f, 1)
			sibling := createChannel(ctx, &f)
			siblingFolder := createFolder(ctx, &f)
			planned := e.plan(ctx)
			takeOut(ctx, sibling.Key())
			moveFolder(ctx, siblingFolder.Key, nil)
			expectFresh(ctx, e, planned)
		},
		Entry("move_channels", moveChannels),
		Entry("rename_channel", renameChannels),
		Entry("rename_group", renameGroups),
		Entry("move_groups", moveGroups),
		Entry("ungroup_groups", ungroupGroups),
		Entry("delete_groups", deleteGroups),
	)

	DescribeTable("Should fail with the plan as it is now when another viewer swaps "+
		"the paths of two records",
		func(ctx SpecContext, k kind) {
			f := createFolder(ctx, nil)
			e := k(ctx, &f, 2)
			planned := e.plan(ctx)
			e.rename(ctx, 0, UniqueChannelName())
			e.rename(ctx, 1, e.names[0])
			e.rename(ctx, 0, e.names[1])
			expectStale(ctx, e, planned)
		},
		Entry("move_channels", moveChannels),
		Entry("move_groups", moveGroups),
		Entry("ungroup_groups", ungroupGroups),
		Entry("delete_groups", deleteGroups),
	)

	DescribeTable("Should apply with the old token when another viewer renames a "+
		"record to its own name",
		func(ctx SpecContext, k kind) {
			f := createFolder(ctx, nil)
			e := k(ctx, &f, 1)
			planned := e.plan(ctx)
			e.rename(ctx, 0, e.names[0])
			expectFresh(ctx, e, planned)
		},
		Entry("move_channels", moveChannels),
		Entry("rename_channel", renameChannels),
		Entry("rename_group", renameGroups),
		Entry("move_groups", moveGroups),
		Entry("ungroup_groups", ungroupGroups),
		Entry("delete_groups", deleteGroups),
	)

	It("Should delete a folder with the old token after another viewer moves its "+
		"channel out", func(ctx SpecContext) {
		g := createFolder(ctx, nil)
		ch := createChannel(ctx, &g)
		e := edit{
			plan: func(ctx SpecContext) impact.Plan {
				GinkgoHelper()
				return MustSucceed(svc.PlanDelete(ctx, db, []group.Key{g.Key}))
			},
			apply: func(ctx SpecContext, token string) error {
				return inTx(ctx, func(tx gorp.Tx) (impact.Plan, error) {
					return svc.ApplyDelete(ctx, tx, []group.Key{g.Key}, token)
				})
			},
		}
		planned := e.plan(ctx)
		takeOut(ctx, ch.Key())
		expectFresh(ctx, e, planned)
		Expect(groups.NewRetrieve().
			Where(group.MatchKeys(g.Key)).
			Exists(ctx, db)).To(BeFalse())
	})
})
