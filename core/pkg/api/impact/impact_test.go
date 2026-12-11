// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Routes", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		plan  freighter.UnaryHandler[apiimpact.PlanRequest, impact.Plan]
		apply freighter.UnaryHandler[apiimpact.ApplyRequest, impact.Plan]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		svc := MustSucceed(apiimpact.NewService(apiimpact.ServiceConfig{
			RBAC:     layer.RBAC,
			Impact:   layer.Impact,
			Tree:     layer.Tree,
			Channel:  layer.Channel,
			Resource: layer.Resource,
		}))
		binder := MustSucceed(bind.NewService(bind.ServiceConfig{
			IdempotencySecret: []byte("secret"),
			Holders:           layer.TaskHolders,
			DB:                db,
			RBAC:              layer.RBAC,
			Held:              apiauth.HeldTables(),
			Mirrors:           channel.MirrorTables(),
		}))
		plan = planOf(bind.Read(binder, svc.Plan))
		apply = planOf(svc.ApplyHandler(binder))
	})

	createChannel := func(ctx SpecContext) channel.Key {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch.Key()
	}
	createTask := func(ctx SpecContext, ch channel.Key) task.Task {
		GinkgoHelper()
		dev := modbustestutil.NewServer(layer.Rack.EmbeddedKey)
		tsk := task.Task{
			Name: "modbus_read",
			Type: "modbus_read",
			Config: msgpack.EncodedJSON{
				"device": dev.Key,
				"channels": []any{map[string]any{
					"type":    "coil",
					"key":     "coil-1",
					"channel": ch,
				}},
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Modbus.Servers.NewWriter(tx).Create(ctx, &dev); err != nil {
				return err
			}
			return layer.Task.NewWriter(tx).Create(ctx, &tsk)
		})).To(Succeed())
		return tsk
	}
	createUser := func(ctx SpecContext) user.User {
		GinkgoHelper()
		return MustSucceed(rbactestutil.CreateUser(
			ctx,
			db,
			layer.RBAC,
			layer.User,
			user.User{Name: uuid.New().String()},
		))
	}
	grant := func(
		ctx SpecContext,
		u user.User,
		actions []access.Action,
		objects ...resource.ID,
	) {
		GinkgoHelper()
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			layer.RBAC,
			layer.User,
			u.Key,
			actions,
			objects...,
		))
	}
	deleteOf := func(keys ...channel.Key) apiimpact.Change {
		return apiimpact.Change{
			Variant: apiimpact.DeleteChange{Records: channel.ResourceIDsFromKeys(keys)},
		}
	}
	retrieve := []access.Action{access.ActionRetrieve}
	exists := func(ctx SpecContext, k channel.Key) bool {
		GinkgoHelper()
		return MustSucceed(layer.Channel.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Exists(ctx, db))
	}

	It("Should list a record that the subject can retrieve", func(ctx SpecContext) {
		ch := createChannel(ctx)
		tsk := createTask(ctx, ch)
		u := createUser(ctx)
		grant(ctx, u, retrieve, channel.ResourceID(ch), task.ResourceID(tsk.Key))
		p := MustSucceed(
			plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{Change: deleteOf(ch)}),
		)
		Expect(p.Entries).To(HaveLen(1))
		Expect(p.Entries[0].Record).To(Equal(task.ResourceID(tsk.Key)))
	})

	It("Should refuse to plan a channel that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		ch := createChannel(ctx)
		u := createUser(ctx)
		Expect(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{Change: deleteOf(ch)})).
			Error().To(MatchError(access.ErrDenied))
	})

	DescribeTable("Should refuse to apply a channel that the subject cannot retrieve",
		func(ctx SpecContext, token string) {
			ch := createChannel(ctx)
			createTask(ctx, ch)
			u := createUser(ctx)
			Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: deleteOf(ch),
				Token:  token,
			})).Error().To(MatchError(access.ErrDenied))
			Expect(exists(ctx, ch)).To(BeTrue())
		},
		Entry("with a token", "zz"),
		Entry("with no token", ""),
	)

	DescribeTable("Should refuse the delete of a calculated channel whose calculation "+
		"reads a channel that the subject cannot retrieve",
		func(ctx SpecContext, resetHidden bool, run func(
			ctx context.Context,
			change apiimpact.Change,
		) error,
		) {
			create := func(dt telem.DataType) channel.Channel {
				ch := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: dt,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Channel.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				return ch
			}
			input := create(telem.Float64T)
			reset := create(telem.BooleanT)
			output := create(telem.Float64T)
			calc := calculation.Calculation{
				Output:     output.Key(),
				Expression: "return " + input.Name + " * 2",
				Operations: []calculation.Operation{{Variant: calculation.MaxOperation{
					Window: calculation.Window{Reset: new(reset.Key())},
				}}},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Calculation.NewWriter(tx).Create(ctx, &calc)
			})).To(Succeed())
			visible, hidden := reset, input
			if resetHidden {
				visible, hidden = input, reset
			}
			u := createUser(ctx)
			grant(
				ctx,
				u,
				[]access.Action{access.ActionRetrieve, access.ActionDelete},
				output.ResourceID(),
				calculation.ResourceID(calc.Key),
				visible.ResourceID(),
			)
			Expect(run(AuthedCtx(ctx, u), deleteOf(output.Key()))).To(SatisfyAll(
				MatchError(access.ErrDenied),
				Not(MatchError(ContainSubstring(hidden.ResourceID().String()))),
			))
			Expect(exists(ctx, output.Key())).To(BeTrue())
		},
		Entry("a plan, with an input hidden", false, func(
			ctx context.Context,
			change apiimpact.Change,
		) error {
			_, err := plan(ctx, apiimpact.PlanRequest{Change: change})
			return err
		}),
		Entry("a plan, with the reset channel hidden", true, func(
			ctx context.Context,
			change apiimpact.Change,
		) error {
			_, err := plan(ctx, apiimpact.PlanRequest{Change: change})
			return err
		}),
		Entry("an apply with a token, with an input hidden", false, func(
			ctx context.Context,
			change apiimpact.Change,
		) error {
			_, err := apply(ctx, apiimpact.ApplyRequest{Change: change, Token: "zz"})
			return err
		}),
	)

	It("Should name the record that the subject named in a retrieve denial", func(
		ctx SpecContext,
	) {
		ch := createChannel(ctx)
		u := createUser(ctx)
		Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{Change: deleteOf(ch)})).
			Error().To(And(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring(
				"cannot retrieve %s",
				channel.ResourceID(ch),
			)),
		))
	})

	DescribeTable(
		"Should name the channel that an apply names and the subject cannot retrieve",
		func(ctx SpecContext, token string) {
			ch := createChannel(ctx)
			createTask(ctx, ch)
			u := createUser(ctx)
			applied, err := apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: deleteOf(ch),
				Token:  token,
			})
			Expect(applied).To(BeZero())
			Expect(err).To(And(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(
					"%s cannot retrieve %s",
					u.ResourceID(),
					channel.ResourceID(ch),
				)),
			))
			_, planned := errors.AsType[impact.PlanChangedError](err)
			Expect(planned).To(BeFalse())
			Expect(exists(ctx, ch)).To(BeTrue())
		},
		Entry("with a token", "zz"),
		Entry("with no token", ""),
	)

	It(
		"Should name the channel that a plan names and the subject cannot retrieve",
		func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx)
			u := createUser(ctx)
			Expect(
				plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{Change: deleteOf(ch)}),
			).
				Error().
				To(And(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(
						"%s cannot retrieve %s",
						u.ResourceID(),
						channel.ResourceID(ch),
					)),
				))
		},
	)

	It("Should name the smallest pick key that is not a record", func(
		ctx SpecContext,
	) {
		ch := createChannel(ctx)
		u := createUser(ctx)
		grant(
			ctx,
			u,
			[]access.Action{access.ActionRetrieve, access.ActionDelete},
			channel.ResourceID(ch),
		)
		unparsed := make(map[string]impact.Effect, 8)
		for c := 'a'; c <= 'h'; c++ {
			unparsed[string(c)] = impact.EffectDelete
		}
		refused := And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("a is not a record")),
		)
		for range 32 {
			Expect(plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{
				Change: deleteOf(ch),
				Picks:  unparsed,
			})).Error().To(refused)
			Expect(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: deleteOf(ch),
				Picks:  unparsed,
			})).Error().To(refused)
		}
		Expect(exists(ctx, ch)).To(BeTrue())
	})

	It("Should name a record that the subject can retrieve in a denial", func(
		ctx SpecContext,
	) {
		ch := createChannel(ctx)
		tsk := createTask(ctx, ch)
		id := task.ResourceID(tsk.Key)
		u := createUser(ctx)
		// Every task and status is visible; the task delete cascades to its status.
		grant(
			ctx,
			u,
			retrieve,
			channel.ResourceID(ch),
			resource.ID{Type: resource.TypeTask},
			resource.ID{Type: resource.TypeStatus},
		)
		grant(ctx, u, []access.Action{access.ActionDelete}, channel.ResourceID(ch))
		// The task delete also needs update on its rack, which is checked first.
		grant(ctx, u, []access.Action{access.ActionUpdate}, tsk.Rack.ResourceID())
		applied, err := apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
			Change: deleteOf(ch),
			Picks:  map[string]impact.Effect{id.String(): impact.EffectDelete},
		})
		Expect(applied).To(BeZero())
		Expect(err).To(And(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring("cannot delete")),
		))
		Expect(err.Error()).ToNot(ContainSubstring("a record that it cannot retrieve"))
		Expect(exists(ctx, ch)).To(BeTrue())
	})

	It("Should apply a current token with a pick that the plan does not reach", func(
		ctx SpecContext,
	) {
		ch := createChannel(ctx)
		tsk := createTask(ctx, createChannel(ctx))
		u := createUser(ctx)
		grant(
			ctx,
			u,
			[]access.Action{access.ActionRetrieve, access.ActionDelete},
			channel.ResourceID(ch),
			task.ResourceID(tsk.Key),
		)
		picks := map[string]impact.Effect{
			task.ResourceID(tsk.Key).String(): impact.EffectDelete,
		}
		picked := MustSucceed(plan(
			AuthedCtx(ctx, u),
			apiimpact.PlanRequest{Change: deleteOf(ch), Picks: picks},
		))
		unpicked := MustSucceed(
			plan(AuthedCtx(ctx, u), apiimpact.PlanRequest{Change: deleteOf(ch)}),
		)
		Expect(picked.Token).To(Equal(unpicked.Token))
		MustSucceed(apply(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
			Change: deleteOf(ch),
			Token:  picked.Token,
			Picks:  picks,
		}))
		Expect(exists(ctx, ch)).To(BeFalse())
		Expect(MustSucceed(layer.Task.NewRetrieve().
			Where(task.MatchKeys(tsk.Key)).
			Exists(ctx, db))).To(BeTrue())
	})

	It("Should send a changed plan through the error codec", func(ctx SpecContext) {
		ch := createChannel(ctx)
		changed := impact.PlanChangedError{Plan: impact.Plan{
			Records: []resource.ID{channel.ResourceID(ch)},
			Entries: []impact.Entry{{
				Record: task.ResourceID(uuid.New()),
				Effect: impact.EffectRestrict,
				Choices: []impact.Effect{
					impact.EffectCancel,
					impact.EffectDelete,
				},
				Default: new(impact.EffectCancel),
			}},
			Token: "0123456789abcdef0123456789abcdef",
		}}
		codec := errors.NewCodec(apiimpact.ErrorProvider())
		decoded := codec.Decode(codec.Encode(changed, false))
		Expect(decoded).To(MatchError("the records that the change touches changed"))
		got, ok := errors.AsType[impact.PlanChangedError](decoded)
		Expect(ok).To(BeTrue())
		Expect(got.Plan).To(Equal(changed.Plan))
	})
})
