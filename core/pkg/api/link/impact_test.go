// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Delete with the user and the secret", Ordered, func() {
	var (
		binder  *bind.Service
		impacts *apiimpact.Service
		// admin may delete each record.
		admin user.User
		// far is the user that the other Core logs in as, with farKey.
		far    user.User
		farKey string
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
	}
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		impacts = MustSucceed(apiimpact.NewService(apiimpact.ServiceConfig{
			RBAC:     svc.RBAC,
			Impact:   svc.Impact,
			Tree:     svc.Tree,
			Channel:  svc.Channel,
			Resource: svc.Resource,
			ImEx:     svc.ImEx,
		}))
		binder = NewBinder(db, svc)
		admin = CreateUser(ctx, db, svc)
		Grant(ctx, db, svc, admin, []access.Action{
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
			return svc.Link.NewWriter(tx).Create(ctx, &created)
		})).To(Succeed())
		return created
	}
	BeforeEach(func(ctx SpecContext) {
		far = CreateUser(ctx, db, svc)
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: uuid.New().String()},
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			if err = svc.Secret.NewWriter(tx).
				Create(ctx, &s, []byte("key")); err != nil {
				return err
			}
			_, farKey, err = svc.APIKey.NewWriter(tx).
				Create(ctx, far.ResourceID(), "link", apikey.Expiry{})
			return err
		})).To(Succeed())
		key = secret.ResourceID(s.Base().Key)
		l = createLink(ctx, s.Base().Key, far.Key)
	})
	deleteOf := func(records ...resource.ID) apiimpact.Change {
		return apiimpact.Change{Variant: apiimpact.DeleteChange{Records: records}}
	}
	planOf := func(res apiimpact.Response, err error) (impact.Plan, error) {
		GinkgoHelper()
		if err != nil {
			return impact.Plan{}, err
		}
		deleted, ok := res.Variant.(apiimpact.DeleteResponse)
		Expect(ok).To(BeTrue())
		return deleted.Plan, nil
	}
	plan := func(
		ctx SpecContext,
		u user.User,
		records ...resource.ID,
	) (impact.Plan, error) {
		return planOf(impacts.PlanHandler(binder)(
			AuthedCtx(ctx, u), apiimpact.PlanRequest{Change: deleteOf(records...)},
		))
	}
	apply := func(
		ctx SpecContext,
		u user.User,
		req apiimpact.ApplyRequest,
	) (impact.Plan, error) {
		return planOf(impacts.ApplyHandler(binder)(AuthedCtx(ctx, u), req))
	}
	logIn := func(ctx SpecContext) (auth.Session, string, error) {
		return svc.Auth.LogIn(ctx, auth.Proof{Variant: auth.APIKeyProof{
			APIKeyCredentials: auth.APIKeyCredentials{Key: farKey},
		}}, nil)
	}
	remaining := func(ctx SpecContext) []resource.ID {
		GinkgoHelper()
		found := MustSucceed(svc.Resource.Retrieve(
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
		Expect(svc.Auth.Authenticate(ctx, token)).Error().
			To(MatchError(auth.ErrInvalidToken))
		Expect(logIn(ctx)).Error().To(MatchError(auth.ErrInvalidCredentials))
	})

	Describe("A secret that another link uses", func() {
		var other link.Link
		use := func(ctx SpecContext) {
			GinkgoHelper()
			s := MustSucceed(resource.ParseUUIDKey(key))
			other = createLink(ctx, s, CreateUser(ctx, db, svc).Key)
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
			u := CreateUser(ctx, db, svc)
			GrantRetrieve(ctx, db, svc, u, key, l.ResourceID())
			Expect(plan(ctx, u, key)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring("a record that it cannot retrieve")),
				Not(MatchError(ContainSubstring(other.Key.String()))),
			))
		})
	})

	DescribeTable("Should list a task that uses the link, and delete it when picked",
		func(ctx SpecContext, typ string) {
			t := task.Task{
				Name:   "Core A " + uuid.New().String(),
				Type:   typ,
				Config: msgpack.EncodedJSON{"link": l.Key.String()},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.Task.NewWriter(tx).Create(ctx, &t)
			})).To(Succeed())
			all := []access.Action{
				access.ActionRetrieve, access.ActionUpdate,
				access.ActionDelete,
			}
			Grant(ctx, db, svc, admin, all, t.ResourceID(), t.Rack.ResourceID())
			p := MustSucceed(plan(ctx, admin, l.ResourceID()))
			Expect(p.Entries).To(ContainElement(holderOf(t.ResourceID())))
			MustSucceed(apply(ctx, admin, apiimpact.ApplyRequest{
				Change: deleteOf(l.ResourceID()),
				Token:  p.Token,
				Picks: map[string]impact.Effect{
					t.ResourceID().String(): impact.EffectDelete,
				},
			}))
			Expect(remaining(ctx)).To(ConsistOf(far.ResourceID(), key))
			Expect(svc.Task.NewRetrieve().
				Where(task.MatchKeys(t.Key)).
				Exists(ctx, db)).To(BeFalse())
		},
		Entry("a backup", "link_backup"),
	)

	It("Should list what holds for the copies over the link, and delete it too", func(
		ctx SpecContext,
	) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Replication.NewWriter(tx).SetDestination(
				ctx, replication.Destination{Link: l.Key, KeepDeleted: true},
			)
		})).To(Succeed())
		Grant(ctx, db, svc, admin, []access.Action{
			access.ActionRetrieve, access.ActionDelete,
		}, replication.DestinationID(l.Key))
		p := MustSucceed(plan(ctx, admin, l.ResourceID()))
		Expect(p.Entries).To(ContainElement(impact.Entry{
			Record: replication.DestinationID(l.Key), Effect: impact.EffectCascade,
		}))
		MustSucceed(apply(ctx, admin, apiimpact.ApplyRequest{
			Change: deleteOf(l.ResourceID()), Token: p.Token,
		}))
		Expect(svc.Replication.Destination(ctx, db, l.Key)).
			To(Equal(replication.Destination{Link: l.Key}))
	})

	It("Should let a person who cannot delete users delete the link alone", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, svc)
		GrantRetrieve(ctx, db, svc, u, everything...)
		GrantWrites(ctx, db, svc, u, resource.ID{Type: resource.TypeCoreLink})
		// A role holds its users, so the delete of a user changes its role.
		Grant(ctx, db, svc, u, []access.Action{access.ActionUpdate},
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
})
