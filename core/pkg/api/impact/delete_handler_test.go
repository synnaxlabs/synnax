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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	apiproject "github.com/synnaxlabs/synnax/pkg/api/project"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("DeleteHandler", Ordered, func() {
	var (
		layer  *service.Layer
		db     *gorp.DB
		binder *bind.Service
		svc    *apiimpact.Service
		// del is the project delete route as the API layer binds it.
		del  freighter.UnaryHandler[apiproject.DeleteRequest, struct{}]
		u    user.User
		proj project.Project
		l    log.Log
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		svc, binder = openRoutes(db, layer)
		del = svc.DeleteHandler(binder, apiproject.DeleteRequest.Records)
	})
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, layer)
		proj = project.Project{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
		l = defaults.Fill(log.Log{Project: &proj.Key, Name: "events"})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Log.NewWriter(tx).Create(ctx, &l)
		})).To(Succeed())
	})
	grant := func(ctx SpecContext, a access.Action, objects ...resource.ID) {
		GinkgoHelper()
		Grant(ctx, db, layer, u, []access.Action{a}, objects...)
	}
	deleteAs := func(ctx context.Context) (struct{}, error) {
		return del(AuthedCtx(ctx, u), apiproject.DeleteRequest{
			Keys: []project.Key{proj.Key},
		})
	}
	projectExists := func(ctx SpecContext) bool {
		GinkgoHelper()
		return MustSucceed(layer.Project.NewRetrieve().
			Where(project.MatchKeys(proj.Key)).
			Exists(ctx, db))
	}
	taskExists := func(ctx SpecContext, key task.Key) bool {
		GinkgoHelper()
		return MustSucceed(layer.Task.NewRetrieve().
			Where(task.MatchKeys(key)).
			Exists(ctx, db))
	}
	// createRunning creates a running task in the project.
	createRunning := func(ctx SpecContext) task.Task {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		t := createRunningTask(ctx, db, layer, ch.Key())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Task.NewWriter(tx).Apply(ctx, t.Key, task.NewSetAction(
				task.SetPayload{Path: []string{"project"}, Value: proj.Key},
			))
			return err
		})).To(Succeed())
		return t
	}

	// grantDelete grants what a delete of the project needs when it holds t.
	grantDelete := func(ctx SpecContext, t task.Task) {
		GinkgoHelper()
		grant(
			ctx,
			access.ActionDelete,
			proj.ResourceID(),
			l.ResourceID(),
			t.ResourceID(),
			resource.ID{Type: resource.TypeStatus},
		)
		grant(ctx, access.ActionUpdate, t.Rack.ResourceID())
	}
	// expectStop expects a stop command for t while t still exists, then runs then. The
	// returned channel closes once it has.
	expectStop := func(ctx SpecContext, t task.Task, then func()) <-chan struct{} {
		GinkgoHelper()
		commands := streamCommands(ctx, layer)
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

	It("Should refuse the delete without delete on the project", func(
		ctx SpecContext,
	) {
		grant(ctx, access.ActionRetrieve, proj.ResourceID())
		grant(ctx, access.ActionDelete, l.ResourceID())
		Expect(deleteAs(ctx)).Error().
			To(Denied(u, access.ActionDelete, proj.ResourceID()))
		Expect(projectExists(ctx)).To(BeTrue())
	})

	It("Should refuse the delete without delete on a log it cascades to", func(
		ctx SpecContext,
	) {
		grant(ctx, access.ActionRetrieve, l.ResourceID())
		grant(ctx, access.ActionDelete, proj.ResourceID())
		Expect(deleteAs(ctx)).Error().
			To(Denied(u, access.ActionDelete, l.ResourceID()))
		Expect(projectExists(ctx)).To(BeTrue())
	})

	It("Should delete the project and its log with delete on both alone", func(
		ctx SpecContext,
	) {
		grant(ctx, access.ActionDelete, proj.ResourceID(), l.ResourceID())
		MustSucceed(deleteAs(ctx))
		Expect(projectExists(ctx)).To(BeFalse())
		Expect(layer.Log.NewRetrieve().
			Where(log.MatchKeys(l.Key)).
			Exists(ctx, db)).To(BeFalse())
	})

	It("Should stop a running task of the project before its record goes", func(
		ctx SpecContext,
	) {
		t := createRunning(ctx)
		grantDelete(ctx, t)
		driver := expectStop(ctx, t, func() {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Status.NewWriter(tx).Set(ctx, &task.Status{
					Owner:   new(t.ResourceID()),
					Variant: status.VariantSuccess,
					Message: "Stopped task",
					Time:    telem.Now(),
				})
			})).To(Succeed())
		})
		MustSucceed(deleteAs(ctx))
		Eventually(driver).Should(BeClosed())
		Expect(taskExists(ctx, t.Key)).To(BeFalse())
		Expect(projectExists(ctx)).To(BeFalse())
	})

	It("Should delete nothing when the stop of a running task fails", func(
		ctx SpecContext,
	) {
		t := createRunning(ctx)
		grantDelete(ctx, t)
		canceled, cancel := context.WithCancel(ctx)
		defer cancel()
		driver := expectStop(ctx, t, cancel)
		Expect(deleteAs(canceled)).Error().To(MatchError(context.Canceled))
		Eventually(driver).Should(BeClosed())
		Expect(taskExists(ctx, t.Key)).To(BeTrue())
		Expect(projectExists(ctx)).To(BeTrue())
	})

	It("Should stop nothing without delete on a running task of the project", func(
		ctx SpecContext,
	) {
		t := createRunning(ctx)
		grant(ctx, access.ActionRetrieve, t.ResourceID())
		grant(
			ctx,
			access.ActionDelete,
			proj.ResourceID(),
			l.ResourceID(),
			resource.ID{Type: resource.TypeStatus},
		)
		grant(ctx, access.ActionUpdate, t.Rack.ResourceID())
		commands := streamCommands(ctx, layer)
		Expect(deleteAs(ctx)).Error().
			To(Denied(u, access.ActionDelete, t.ResourceID()))
		Consistently(commands).WithTimeout(500 * time.Millisecond).ShouldNot(Receive())
		Expect(taskExists(ctx, t.Key)).To(BeTrue())
		Expect(projectExists(ctx)).To(BeTrue())
	})
})
