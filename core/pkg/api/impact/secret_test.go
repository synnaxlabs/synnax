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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Secret and user deletes", Ordered, func() {
	var (
		layer  *service.Layer
		db     *gorp.DB
		binder *bind.Service
		svc    *apiimpact.Service
		// admin may delete each record.
		admin user.User
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		layer, db = openLayer(ctx)
		svc, binder = openRoutes(db, layer)
		admin = CreateUser(ctx, db, layer)
		Grant(ctx, db, layer, admin, []access.Action{
			access.ActionRetrieve, access.ActionUpdate, access.ActionDelete,
		},
			resource.ID{Type: resource.TypeUser},
			resource.ID{Type: resource.TypeRole},
			resource.ID{Type: resource.TypeSecret},
			resource.ID{Type: resource.TypeStatus},
			resource.ID{Type: resource.TypeTask},
			resource.ID{Type: resource.TypeRack},
		)
	})
	deletes := func(records ...resource.ID) apiimpact.Change {
		return apiimpact.Change{Variant: apiimpact.DeleteChange{Records: records}}
	}
	plan := func(ctx SpecContext, records ...resource.ID) (impact.Plan, error) {
		return planOf(svc.PlanHandler(binder))(
			AuthedCtx(ctx, admin), apiimpact.PlanRequest{Change: deletes(records...)},
		)
	}

	It("Should refuse to plan the delete of a root user", func(ctx SpecContext) {
		root := user.User{Key: uuid.New(), Name: "root", RootUser: true}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[user.Key, *user.User](tx).Set(ctx, &root)
		})).To(Succeed())
		Expect(plan(ctx, root.ResourceID())).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("cannot delete root user")),
		))
	})

	It("Should stop and delete a picked task that holds a secret", func(
		ctx SpecContext,
	) {
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "Key of Core A"},
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Secret.NewWriter(tx).Create(ctx, &s, []byte("key"))
		})).To(Succeed())
		key, far := secret.ResourceID(s.Base().Key), CreateUser(ctx, db, layer)
		r := rack.Rack{Name: "Driver"}
		t := task.Task{
			Name:   "Alerts",
			Type:   pagerduty.AlertTaskType,
			Config: msgpack.EncodedJSON{"routing_key": key.Key, "alerts": []any{}},
			Status: &task.Status{
				Variant: status.VariantSuccess,
				Message: "Task is running",
				Time:    telem.Now(),
				Details: task.StatusDetails{Running: true},
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
				return err
			}
			t.Rack = new(r.Key)
			return layer.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		records := []resource.ID{key, far.ResourceID()}
		Expect(MustSucceed(plan(ctx, records...)).Entries).
			To(ContainElement(impact.Entry{
				Record:  t.ResourceID(),
				Effect:  impact.EffectRestrict,
				Choices: []impact.Effect{impact.EffectCancel, impact.EffectDelete},
				Default: new(impact.EffectCancel),
			}))
		commands := streamCommands(ctx, layer)
		driver := make(chan struct{})
		go func() {
			defer GinkgoRecover()
			defer close(driver)
			var cmd task.Command
			Eventually(commands).Should(Receive(&cmd))
			Expect(cmd.Type).To(Equal("stop"))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Status.NewWriter(tx).Set(ctx, &task.Status{
					Owner:   new(t.ResourceID()),
					Variant: status.VariantSuccess,
					Message: "Stopped task",
					Time:    telem.Now(),
				})
			})).To(Succeed())
		}()
		MustSucceed(
			svc.ApplyHandler(binder)(AuthedCtx(ctx, admin), apiimpact.ApplyRequest{
				Change: deletes(records...),
				Picks: map[string]impact.Effect{
					t.ResourceID().String(): impact.EffectDelete,
				},
			}),
		)
		Eventually(driver).Should(BeClosed())
		Expect(layer.Resource.Retrieve(
			ctx, db, func(resource.ID) bool { return true }, records...,
		)).To(BeEmpty())
		Expect(layer.Task.NewRetrieve().
			Where(task.MatchKeys(t.Key)).
			Exists(ctx, db)).To(BeFalse())
	})
})
