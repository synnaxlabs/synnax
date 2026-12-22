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
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Actions", Ordered, func() {
	var (
		dist     testutil.Node
		db       *gorp.DB
		svc      *channel.Service
		groupSvc *group.Service
		rec      *Recorder[channel.Key, channel.Action]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		dist = testutil.NewNode(ctx)
		db = dist.DB
		var cfg channel.ServiceConfig
		cfg, groupSvc = serviceConfig(ctx, dist, db)
		svc = MustOpen(channel.OpenService(ctx, cfg))
	})
	BeforeEach(func() {
		rec = &Recorder[channel.Key, channel.Action]{}
		DeferCleanup(svc.Actions().OnChange(rec.Record))
	})
	create := func(ctx context.Context, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		ch.Name = UniqueChannelName()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	apply := func(ctx context.Context, key channel.Key, acts ...channel.Action) (
		[]channel.Action,
		error,
	) {
		var computed []channel.Action
		err := db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			computed, err = svc.NewWriter(tx).
				WithDispatchKey("dk").
				Apply(ctx, key, acts...)
			return err
		})
		return computed, err
	}
	retrieve := func(ctx context.Context, key channel.Key) channel.Channel {
		GinkgoHelper()
		var res channel.Channel
		Expect(svc.NewRetrieve().
			Where(channel.MatchKeys(key)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		return res
	}
	set := func(path string, value any) channel.Action {
		return channel.NewSetAction(
			channel.SetPayload{Path: []string{path}, Value: value},
		)
	}
	index := channel.Channel{DataType: telem.TimestampT, IsIndex: true}
	virtual := channel.Channel{DataType: telem.Float64T, Virtual: true}

	It("Should attach a create that holds the stored channel", func(ctx SpecContext) {
		ch := create(ctx, index)
		frames := rec.Snapshot()
		Expect(frames).To(HaveLen(1))
		Expect(frames[0].Key).To(Equal(ch.Key()))
		Expect(frames[0].Actions).To(Equal([]channel.Action{
			channel.NewCreateAction(
				channel.CreatePayload{Channel: retrieve(ctx, ch.Key())},
			),
		}))
	})

	It("Should attach announced actions as one batch without applying them", func(
		ctx SpecContext,
	) {
		ch := create(ctx, virtual)
		recorded := len(rec.Snapshot())
		acts := []channel.Action{set("description", "announced")}
		var id uint64
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			id = svc.NewWriter(tx).WithDispatchKey("dk").Announce(ch.Key(), acts...)
			return nil
		})).To(Succeed())
		Expect(rec.Snapshot()[recorded:]).To(ConsistOf(SatisfyAll(
			HaveField("Key", ch.Key()),
			HaveField("ID", id),
			HaveField("DispatchKey", "dk"),
			HaveField("Actions", Equal(acts)),
		)))
		Expect(retrieve(ctx, ch.Key())).To(Equal(ch))
	})

	It(
		"Should not attach a create when it retrieves a channel by name",
		func(ctx SpecContext) {
			ch := create(ctx, virtual)
			recorded := len(rec.Snapshot())
			chs := []channel.Channel{{
				Name:     ch.Name,
				DataType: telem.Float64T,
				Virtual:  true,
			}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					CreateMany(ctx, &chs, channel.RetrieveIfNameExists())
			})).To(Succeed())
			Expect(chs).To(HaveLen(1))
			Expect(chs[0]).To(Equal(retrieve(ctx, ch.Key())))
			Expect(rec.Snapshot()).To(HaveLen(recorded))
		},
	)

	It("Should change the data type of a channel that stores its samples", func(
		ctx SpecContext,
	) {
		idx := create(ctx, index)
		ch := create(ctx, channel.Channel{
			DataType:   telem.Float32T,
			LocalIndex: idx.LocalKey,
		})
		act := set("data_type", "float64")
		Expect(apply(ctx, ch.Key(), act)).To(BeEmpty())
		Expect(retrieve(ctx, ch.Key()).DataType).To(Equal(telem.Float64T))
		frames := rec.Snapshot()
		Expect(frames[len(frames)-1].Actions).To(Equal([]channel.Action{act}))
	})

	DescribeTable("Should refuse a data type edit, with a path error on the data type",
		func(
			ctx SpecContext,
			open func(context.Context) channel.Channel,
			value string,
			reason string,
		) {
			ch := open(ctx)
			recorded := len(rec.Snapshot())
			Expect(apply(ctx, ch.Key(), set("data_type", value))).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("data_type")),
				MatchError(ContainSubstring(reason)),
			))
			Expect(retrieve(ctx, ch.Key())).To(Equal(ch))
			Expect(rec.Snapshot()).To(HaveLen(recorded))
		},
		Entry("of a built-in channel", func(ctx context.Context) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Declare(ctx, &ch)
			})).To(Succeed())
			return retrieve(ctx, ch.Key())
		}, "float32", "built-in channel"),
		Entry("to an unknown data type", func(ctx context.Context) channel.Channel {
			GinkgoHelper()
			return create(ctx, virtual)
		}, "double", `unknown data type "double"`),
		Entry("to video, when stored", func(ctx context.Context) channel.Channel {
			GinkgoHelper()
			idx := create(ctx, index)
			return create(ctx, channel.Channel{
				DataType:   telem.BytesT,
				LocalIndex: idx.LocalKey,
			})
		}, "video", "a video channel must be virtual"),
	)

	It("Should change the data type of a virtual channel to video", func(
		ctx SpecContext,
	) {
		ch := create(ctx, virtual)
		Expect(apply(ctx, ch.Key(), set("data_type", "video"))).To(BeEmpty())
		Expect(retrieve(ctx, ch.Key()).DataType).To(Equal(telem.VideoT))
	})

	It("Should rename the channel and attach the rename", func(ctx SpecContext) {
		ch := create(ctx, index)
		name := UniqueChannelName()
		rename := channel.NewRenameAction(channel.RenamePayload{Name: name})
		Expect(apply(ctx, ch.Key(), rename)).To(BeEmpty())
		Expect(retrieve(ctx, ch.Key()).Name).To(Equal(name))
		frames := rec.Snapshot()
		Expect(frames[len(frames)-1].DispatchKey).To(Equal("dk"))
		Expect(frames[len(frames)-1].Actions).To(Equal([]channel.Action{rename}))
	})

	It("Should attach a rename for each renamed channel", func(ctx SpecContext) {
		ch := create(ctx, index)
		name := UniqueChannelName()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Rename(ctx, ch.Key(), name, false)
		})).To(Succeed())
		frames := rec.Snapshot()
		Expect(frames[len(frames)-1].Actions).To(Equal([]channel.Action{
			channel.NewRenameAction(channel.RenamePayload{Name: name}),
		}))
	})

	It("Should attach a set of the group for each channel", func(ctx SpecContext) {
		ch := create(ctx, index)
		g := group.Group{Name: "Channels", Scope: "channel"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Create(ctx, &g)
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).SetGroup(ctx, &g.Key, ch.Key())
		})).To(Succeed())
		Expect(retrieve(ctx, ch.Key()).Group).To(Equal(&g.Key))
		frames := rec.Snapshot()
		Expect(frames[len(frames)-1].Actions).To(Equal([]channel.Action{
			set("group", &g.Key),
		}))
	})

	DescribeTable("Should refuse a path outside the editable fields", func(
		ctx SpecContext,
		path string,
		value any,
	) {
		ch := create(ctx, index)
		Expect(apply(ctx, ch.Key(), set(path, value))).
			Error().To(MatchError(validate.ErrValidation))
		Expect(retrieve(ctx, ch.Key())).To(Equal(ch))
	},
		Entry("name", "name", "renamed"),
		Entry("data_type", "data_type", "float64"),
		Entry("is_index", "is_index", false),
		Entry("virtual", "virtual", true),
		Entry("expression", "expression", "return 1"),
		Entry("operations", "operations", []any{}),
	)

	DescribeTable("Should refuse a remove or move outside the editable fields", func(
		ctx SpecContext,
		act channel.Action,
	) {
		ch := create(ctx, index)
		recorded := len(rec.Snapshot())
		Expect(apply(ctx, ch.Key(), act)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("the path names no editable field")),
		))
		Expect(retrieve(ctx, ch.Key())).To(Equal(ch))
		Expect(rec.Snapshot()).To(HaveLen(recorded))
	},
		Entry(
			"a remove of name",
			channel.NewRemoveAction(channel.RemovePayload{Key: "name"}),
		),
		Entry(
			"a remove of is_index",
			channel.NewRemoveAction(channel.RemovePayload{Key: "is_index"}),
		),
		Entry(
			"a move in is_index",
			channel.NewMoveAction(
				channel.MovePayload{Path: []string{"is_index"}, Key: "a"},
			),
		),
	)

	DescribeTable("Should refuse a remove or move of the data type", func(
		ctx SpecContext,
		act channel.Action,
		msg string,
	) {
		ch := create(ctx, virtual)
		recorded := len(rec.Snapshot())
		Expect(apply(ctx, ch.Key(), act)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(msg)),
		))
		Expect(retrieve(ctx, ch.Key())).To(Equal(ch))
		Expect(rec.Snapshot()).To(HaveLen(recorded))
	},
		Entry(
			"a remove",
			channel.NewRemoveAction(channel.RemovePayload{Key: "data_type"}),
			"[data_type]: the document requires a value",
		),
		Entry(
			"a move",
			channel.NewMoveAction(
				channel.MovePayload{Path: []string{"data_type"}, Key: "a"},
			),
			"[data_type]: the value is not a list",
		),
	)

	It("Should reject a create", func(ctx SpecContext) {
		ch := create(ctx, index)
		Expect(apply(
			ctx,
			ch.Key(),
			channel.NewCreateAction(channel.CreatePayload{Channel: ch}),
		)).Error().To(MatchError(ContainSubstring(
			"only the Core dispatches a channel create",
		)))
	})

	It("Should attach a set of a data type that the Core changes", func(
		ctx SpecContext,
	) {
		ch := create(ctx, virtual)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).ChangeDataType(ctx, ch.Key(), telem.Int32T)
		})).To(Succeed())
		frames := rec.Snapshot()
		Expect(frames[len(frames)-1].Actions).To(Equal([]channel.Action{
			set("data_type", telem.Int32T),
		}))
	})
})
