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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Running task deletes", Ordered, func() {
	var (
		layer  *service.Layer
		db     *gorp.DB
		binder *bind.Service
		svc    *apiimpact.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		svc, binder = openRoutes(db, layer)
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
	// reportStopped writes the status a task writes when it stops.
	reportStopped := func(ctx SpecContext, t task.Task) {
		GinkgoHelper()
		stat := task.Status{
			Owner:   new(t.ResourceID()),
			Variant: status.VariantSuccess,
			Message: "Stopped task",
			Time:    telem.Now(),
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Status.NewWriter(tx).Set(ctx, &stat)
		})).To(Succeed())
	}
	taskExists := func(ctx SpecContext, k task.Key) bool {
		GinkgoHelper()
		return MustSucceed(layer.Task.NewRetrieve().
			Where(task.MatchKeys(k)).
			Exists(ctx, db))
	}
	channelExists := func(ctx SpecContext, k channel.Key) bool {
		GinkgoHelper()
		return MustSucceed(layer.Channel.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Exists(ctx, db))
	}
	grant := func(ctx SpecContext, u user.User, a access.Action, objects ...resource.ID) {
		GinkgoHelper()
		MustSucceed(rbactestutil.Grant(
			ctx,
			db,
			layer.RBAC,
			layer.User,
			u.Key,
			[]access.Action{a},
			objects...,
		))
	}
	// grantDelete grants u what a delete of ch and of t needs.
	grantDelete := func(ctx SpecContext, u user.User, ch channel.Key, t task.Task) {
		GinkgoHelper()
		grant(ctx, u, access.ActionRetrieve, channel.ResourceID(ch), t.ResourceID())
		grant(ctx, u, access.ActionDelete, channel.ResourceID(ch), t.ResourceID())
		grant(ctx, u, access.ActionDelete, resource.ID{Type: resource.TypeStatus})
		grant(ctx, u, access.ActionUpdate, t.Rack.ResourceID())
	}
	deleteOf := func(ch channel.Key) apiimpact.Change {
		return apiimpact.Change{Variant: apiimpact.DeleteChange{
			Records: []resource.ID{channel.ResourceID(ch)},
		}}
	}
	// expectStop expects a stop command for t while t still exists, then runs then. The
	// returned channel closes once it has.
	expectStop := func(
		ctx SpecContext,
		commands <-chan task.Command,
		t task.Task,
		then func(),
	) <-chan struct{} {
		driver := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(driver)
			var cmd task.Command
			Eventually(commands).Should(Receive(&cmd))
			Expect(cmd.Task).To(Equal(t.Key))
			Expect(cmd.Type).To(Equal("stop"))
			Expect(taskExists(ctx, t.Key)).To(BeTrue())
			then()
		}()
		return driver
	}

	It("Should stop a running task that a delete pick removes before its record goes",
		func(ctx SpecContext) {
			ch := createChannel(ctx)
			t := createRunningTask(ctx, db, layer, ch)
			u := CreateUser(ctx, db, layer)
			grantDelete(ctx, u, ch, t)
			driver := expectStop(ctx, streamCommands(ctx, layer), t, func() {
				reportStopped(ctx, t)
			})
			MustSucceed(
				svc.ApplyHandler(binder)(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
					Change: deleteOf(ch),
					Picks: map[string]impact.Effect{
						t.ResourceID().String(): impact.EffectDelete,
					},
				}),
			)
			Eventually(driver).Should(BeClosed())
			Expect(taskExists(ctx, t.Key)).To(BeFalse())
			Expect(channelExists(ctx, ch)).To(BeFalse())
		},
	)

	It("Should stop nothing for a caller that picks a task it cannot retrieve", func(
		ctx SpecContext,
	) {
		ch := createChannel(ctx)
		t := createRunningTask(ctx, db, layer, ch)
		u := CreateUser(ctx, db, layer)
		grant(ctx, u, access.ActionRetrieve, channel.ResourceID(ch))
		grant(ctx, u, access.ActionDelete, channel.ResourceID(ch))
		commands := streamCommands(ctx, layer)
		Expect(svc.ApplyHandler(binder)(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
			Change: deleteOf(ch),
			Picks: map[string]impact.Effect{
				t.ResourceID().String(): impact.EffectDelete,
			},
		})).Error().To(SatisfyAll(
			MatchError(access.ErrDenied),
			MatchError(ContainSubstring("a record that it cannot retrieve")),
			Not(MatchError(ContainSubstring(t.Key.String()))),
		))
		Consistently(commands).WithTimeout(500 * time.Millisecond).ShouldNot(Receive())
		Expect(taskExists(ctx, t.Key)).To(BeTrue())
		Expect(channelExists(ctx, ch)).To(BeTrue())
	})

	It("Should stop nothing when the write refuses a record that the delete removes",
		func(ctx SpecContext) {
			ch := createChannel(ctx)
			t := createRunningTask(ctx, db, layer, ch)
			u := CreateUser(ctx, db, layer)
			grant(ctx, u, access.ActionRetrieve, channel.ResourceID(ch), t.ResourceID())
			grant(ctx, u, access.ActionDelete, t.ResourceID())
			grant(ctx, u, access.ActionDelete, resource.ID{Type: resource.TypeStatus})
			grant(ctx, u, access.ActionUpdate, t.Rack.ResourceID())
			commands := streamCommands(ctx, layer)
			Expect(svc.ApplyHandler(binder)(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
				Change: deleteOf(ch),
				Picks: map[string]impact.Effect{
					t.ResourceID().String(): impact.EffectDelete,
				},
			})).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(
					"cannot %s %s",
					access.ActionDelete,
					channel.ResourceID(ch),
				)),
			))
			Consistently(commands).
				WithTimeout(500 * time.Millisecond).
				ShouldNot(Receive())
			Expect(taskExists(ctx, t.Key)).To(BeTrue())
			Expect(channelExists(ctx, ch)).To(BeTrue())
		},
	)

	It("Should delete nothing when the stop fails", func(ctx SpecContext) {
		ch := createChannel(ctx)
		t := createRunningTask(ctx, db, layer, ch)
		u := CreateUser(ctx, db, layer)
		grantDelete(ctx, u, ch, t)
		canceled, cancel := context.WithCancel(ctx)
		defer cancel()
		reqCtx := AuthedCtx(canceled, u)
		driver := expectStop(ctx, streamCommands(ctx, layer), t, cancel)
		Expect(svc.ApplyHandler(binder)(reqCtx, apiimpact.ApplyRequest{
			Change: deleteOf(ch),
			Picks: map[string]impact.Effect{
				t.ResourceID().String(): impact.EffectDelete,
			},
		})).Error().To(MatchError(context.Canceled))
		Eventually(driver).Should(BeClosed())
		Expect(taskExists(ctx, t.Key)).To(BeTrue())
		Expect(channelExists(ctx, ch)).To(BeTrue())
	})

	Describe("Drop", func() {
		// grantDrop grants u what a drop of ch from t needs: the delete of ch and an
		// update of t.
		grantDrop := func(ctx SpecContext, u user.User, ch channel.Key, t task.Task) {
			GinkgoHelper()
			grant(ctx, u, access.ActionRetrieve, channel.ResourceID(ch), t.ResourceID())
			grant(ctx, u, access.ActionDelete, channel.ResourceID(ch))
			grant(ctx, u, access.ActionUpdate, t.ResourceID())
		}
		retrieveTask := func(ctx SpecContext, k task.Key) task.Task {
			GinkgoHelper()
			var t task.Task
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchKeys(k)).
				Entry(&t).
				Exec(ctx, db)).To(Succeed())
			return t
		}
		dropFrom := func(t task.Task) map[string]impact.Effect {
			return map[string]impact.Effect{t.ResourceID().String(): impact.EffectDrop}
		}

		It(
			"Should stop a running task that a drop pick takes a channel from, and keep it",
			func(ctx SpecContext) {
				ch := createChannel(ctx)
				t := createRunningTask(ctx, db, layer, ch)
				before := retrieveTask(ctx, t.Key)
				u := CreateUser(ctx, db, layer)
				grantDrop(ctx, u, ch, t)
				driver := expectStop(ctx, streamCommands(ctx, layer), t, func() {
					reportStopped(ctx, t)
				})
				MustSucceed(
					svc.ApplyHandler(binder)(AuthedCtx(ctx, u), apiimpact.ApplyRequest{
						Change: deleteOf(ch),
						Picks:  dropFrom(t),
					}),
				)
				Eventually(driver).Should(BeClosed())
				Expect(channelExists(ctx, ch)).To(BeFalse())
				after := retrieveTask(ctx, t.Key)
				Expect(after.Config["channels"]).To(BeEmpty())
				Expect(after.ConfigHash).ToNot(Equal(before.ConfigHash))
			},
		)

		It("Should change nothing when the stop of a task that a pick drops from fails",
			func(ctx SpecContext) {
				ch := createChannel(ctx)
				t := createRunningTask(ctx, db, layer, ch)
				before := retrieveTask(ctx, t.Key)
				u := CreateUser(ctx, db, layer)
				grantDrop(ctx, u, ch, t)
				canceled, cancel := context.WithCancel(ctx)
				defer cancel()
				driver := expectStop(ctx, streamCommands(ctx, layer), t, cancel)
				Expect(svc.ApplyHandler(binder)(
					AuthedCtx(canceled, u),
					apiimpact.ApplyRequest{Change: deleteOf(ch), Picks: dropFrom(t)},
				)).Error().To(MatchError(context.Canceled))
				Eventually(driver).Should(BeClosed())
				Expect(channelExists(ctx, ch)).To(BeTrue())
				Expect(retrieveTask(ctx, t.Key).ConfigHash).To(Equal(before.ConfigHash))
			},
		)

		It("Should stop nothing when the write refuses the task that a drop rewrites",
			func(ctx SpecContext) {
				ch := createChannel(ctx)
				t := createRunningTask(ctx, db, layer, ch)
				before := retrieveTask(ctx, t.Key)
				u := CreateUser(ctx, db, layer)
				grant(
					ctx,
					u,
					access.ActionRetrieve,
					channel.ResourceID(ch),
					t.ResourceID(),
				)
				grant(ctx, u, access.ActionDelete, channel.ResourceID(ch))
				commands := streamCommands(ctx, layer)
				Expect(svc.ApplyHandler(binder)(
					AuthedCtx(ctx, u),
					apiimpact.ApplyRequest{Change: deleteOf(ch), Picks: dropFrom(t)},
				)).Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(
						"cannot %s %s",
						access.ActionUpdate,
						t.ResourceID(),
					)),
				))
				Consistently(commands).
					WithTimeout(500 * time.Millisecond).
					ShouldNot(Receive())
				Expect(channelExists(ctx, ch)).To(BeTrue())
				Expect(retrieveTask(ctx, t.Key).ConfigHash).To(Equal(before.ConfigHash))
			},
		)
	})
})
