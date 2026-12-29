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
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Link deletes", Ordered, func() {
	var (
		layer  *service.Layer
		db     *gorp.DB
		binder *bind.Service
		svc    *apiimpact.Service
		// admin may delete each record.
		admin user.User
		// far is the user that the other Core logs in as, with apiKey.
		far    user.User
		apiKey string
		// key is the secret of l.
		key resource.ID
		l   link.Link
	)
	everything := []resource.ID{
		{Type: resource.TypeCoreLink},
		{Type: resource.TypeUser},
		{Type: resource.TypeRole},
		{Type: resource.TypeSecret},
		{Type: resource.TypeStatus},
		{Type: resource.TypeTask},
		{Type: resource.TypeRack},
	}
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		layer, db = openLayer(ctx)
		svc, binder = openRoutes(db, layer)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Core.NewWriter(tx).Rename(ctx, "Core B")
		})).To(Succeed())
		admin = CreateUser(ctx, db, layer)
		Grant(ctx, db, layer, admin, []access.Action{
			access.ActionRetrieve, access.ActionUpdate, access.ActionDelete,
		}, everything...)
	})
	createLink := func(ctx SpecContext, s secret.Key, u user.Key) link.Link {
		GinkgoHelper()
		created := link.Link{
			Name: "Core A " + uuid.New().String(),
			Route: link.Route{Variant: link.DialRoute{
				Address: net.Address{Host: "core-a.example.com"},
				Transport: tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
					ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
				}}},
				User: &u,
			}},
			Secret: s,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Link.NewWriter(tx).Create(ctx, &created)
		})).To(Succeed())
		return created
	}
	BeforeEach(func(ctx SpecContext) {
		far = CreateUser(ctx, db, layer)
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: uuid.New().String()},
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			if err = layer.Secret.NewWriter(tx).
				Create(ctx, &s, []byte("key")); err != nil {
				return err
			}
			_, apiKey, err = layer.APIKey.NewWriter(tx).
				Create(ctx, far.ResourceID(), "link", apikey.Expiry{})
			return err
		})).To(Succeed())
		key = secret.ResourceID(s.Base().Key)
		l = createLink(ctx, s.Base().Key, far.Key)
	})
	deleteOf := func(records ...resource.ID) apiimpact.Change {
		return apiimpact.Change{Variant: apiimpact.DeleteChange{Records: records}}
	}
	plan := func(
		ctx SpecContext,
		u user.User,
		records ...resource.ID,
	) (impact.Plan, error) {
		return planOf(svc.PlanHandler(binder))(
			AuthedCtx(ctx, u), apiimpact.PlanRequest{Change: deleteOf(records...)},
		)
	}
	apply := func(
		ctx SpecContext,
		u user.User,
		req apiimpact.ApplyRequest,
	) (impact.Plan, error) {
		return planOf(svc.ApplyHandler(binder))(AuthedCtx(ctx, u), req)
	}
	logIn := func(ctx SpecContext) (auth.Session, string, error) {
		return layer.Auth.LogIn(ctx, auth.Proof{Variant: auth.APIKeyProof{
			APIKeyCredentials: auth.APIKeyCredentials{Key: apiKey},
		}}, nil)
	}
	remaining := func(ctx SpecContext) []resource.ID {
		GinkgoHelper()
		found := MustSucceed(layer.Resource.Retrieve(
			ctx,
			db,
			func(resource.ID) bool { return true },
			l.ResourceID(), far.ResourceID(), key,
		))
		ids := make([]resource.ID, len(found))
		for i, r := range found {
			ids[i] = r.ID
		}
		return ids
	}
	holderOf := func(id resource.ID) impact.Entry {
		return impact.Entry{
			Record:  id,
			Effect:  impact.EffectRestrict,
			Choices: []impact.Effect{impact.EffectCancel, impact.EffectDelete},
			Default: new(impact.EffectCancel),
		}
	}

	It("Should list the link as the one holder of its secret", func(ctx SpecContext) {
		Expect(MustSucceed(plan(ctx, admin, key)).Entries).
			To(Equal([]impact.Entry{holderOf(l.ResourceID())}))
	})

	It("Should delete the link, its user, and its secret, and end the login", func(
		ctx SpecContext,
	) {
		_, token := MustSucceed2(logIn(ctx))
		records := []resource.ID{key, far.ResourceID(), l.ResourceID()}
		p := MustSucceed(plan(ctx, admin, records...))
		for _, e := range p.Entries {
			Expect(e.Record.Type).To(Equal(resource.TypeStatus))
		}
		MustSucceed(apply(ctx, admin, apiimpact.ApplyRequest{
			Change: deleteOf(records...), Token: p.Token,
		}))
		Expect(remaining(ctx)).To(BeEmpty())
		Expect(layer.Auth.Authenticate(ctx, token)).Error().
			To(MatchError(auth.ErrInvalidToken))
		Expect(logIn(ctx)).Error().To(MatchError(auth.ErrInvalidCredentials))
	})

	Describe("A secret that another link uses", func() {
		var other link.Link
		use := func(ctx SpecContext) {
			GinkgoHelper()
			s := MustSucceed(resource.ParseUUIDKey(key))
			other = createLink(ctx, s, CreateUser(ctx, db, layer).Key)
		}

		It("Should refuse the whole write", func(ctx SpecContext) {
			use(ctx)
			Expect(MustSucceed(plan(ctx, admin, key)).Entries).To(ConsistOf(
				holderOf(l.ResourceID()), holderOf(other.ResourceID()),
			))
			Expect(apply(ctx, admin, apiimpact.ApplyRequest{
				Change: deleteOf(l.ResourceID(), far.ResourceID(), key),
			})).Error().To(MatchError(validate.ErrValidation))
			Expect(remaining(ctx)).To(HaveLen(3))
		})

		It("Should refuse the whole write when the use comes after the plan", func(
			ctx SpecContext,
		) {
			records := []resource.ID{l.ResourceID(), far.ResourceID(), key}
			p := MustSucceed(plan(ctx, admin, records...))
			use(ctx)
			Expect(apply(ctx, admin, apiimpact.ApplyRequest{
				Change: deleteOf(records...), Token: p.Token,
			})).Error().To(MatchError(ContainSubstring(
				"the records that the change touches changed",
			)))
			Expect(remaining(ctx)).To(HaveLen(3))
		})

		It("Should not tell a person of a holder that they cannot retrieve", func(
			ctx SpecContext,
		) {
			use(ctx)
			u := CreateUser(ctx, db, layer)
			GrantRetrieve(ctx, db, layer, u, key, l.ResourceID())
			Expect(plan(ctx, u, key)).Error().To(refused(other.Key.String()))
		})
	})

	It("Should refuse to plan the delete of a root user", func(ctx SpecContext) {
		root := user.User{Key: uuid.New(), Name: "root", RootUser: true}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[user.Key, *user.User](tx).Set(ctx, &root)
		})).To(Succeed())
		Expect(plan(ctx, admin, root.ResourceID())).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("cannot delete root user")),
		))
	})

	It("Should let a person who cannot delete users delete the link alone", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, layer)
		GrantRetrieve(ctx, db, layer, u, everything...)
		GrantWrites(ctx, db, layer, u, resource.ID{Type: resource.TypeCoreLink})
		// A role holds its users, so the delete of a user changes its role.
		Grant(ctx, db, layer, u, []access.Action{access.ActionUpdate},
			resource.ID{Type: resource.TypeRole})
		Expect(apply(ctx, u, apiimpact.ApplyRequest{
			Change: deleteOf(l.ResourceID(), far.ResourceID()),
		})).Error().To(Denied(u, access.ActionDelete, far.ResourceID()))
		Expect(remaining(ctx)).To(HaveLen(3))
		MustSucceed(apply(ctx, u, apiimpact.ApplyRequest{
			Change: deleteOf(l.ResourceID()),
		}))
		Expect(remaining(ctx)).To(ConsistOf(far.ResourceID(), key))
	})

	It("Should stop and delete a picked task that holds one of the records", func(
		ctx SpecContext,
	) {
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
		records := []resource.ID{l.ResourceID(), far.ResourceID(), key}
		Expect(MustSucceed(plan(ctx, admin, records...)).Entries).
			To(ContainElement(holderOf(t.ResourceID())))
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
		MustSucceed(apply(ctx, admin, apiimpact.ApplyRequest{
			Change: deleteOf(records...),
			Picks: map[string]impact.Effect{
				t.ResourceID().String(): impact.EffectDelete,
			},
		}))
		Eventually(driver).Should(BeClosed())
		Expect(remaining(ctx)).To(BeEmpty())
		Expect(layer.Task.NewRetrieve().
			Where(task.MatchKeys(t.Key)).
			Exists(ctx, db)).To(BeFalse())
	})
})
