// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package master_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		env     *racktestutil.Services
		svc     *master.Service
		tx      gorp.Tx
		rackKey rack.Key
	)
	BeforeEach(func(ctx SpecContext) {
		env = racktestutil.OpenServices(ctx)
		rackKey = env.Rack.EmbeddedKey
		svc = MustOpen(master.OpenService(ctx, master.ServiceConfig{
			DB:     env.DB,
			Status: env.Status,
		}))
		tx = DeferClose(env.DB.OpenTx())
	})

	create := func(ctx context.Context, iface string) master.Master {
		GinkgoHelper()
		m := master.Master{
			Key:       uuid.New(),
			Rack:      rackKey,
			Name:      "EtherCAT " + iface,
			Interface: iface,
		}
		Expect(gorp.NewCreate[master.Key, *master.Master]().Entry(&m).Exec(ctx, tx)).
			To(Succeed())
		return m
	}

	Describe("Idempotency", func() {
		It("Should record the keys of a create in the index", func(ctx SpecContext) {
			rec := gorp.IdempotencyRecord[master.Key]{
				Keys: []master.Key{uuid.New()},
				Hash: []byte{1},
			}
			Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})

	Describe("OpenService", func() {
		It("Should reject a config missing the DB", func(ctx SpecContext) {
			Expect(master.OpenService(ctx, master.ServiceConfig{})).Error().
				To(MatchError(ContainSubstring("db: must be non-nil")))
		})

		It("Should reject a config missing the status service", func(ctx SpecContext) {
			Expect(master.OpenService(ctx, master.ServiceConfig{DB: env.DB})).Error().
				To(MatchError(ContainSubstring("status: must be non-nil")))
		})

		It("Should let a later config override an earlier one", func() {
			cfg := master.ServiceConfig{DB: env.DB}.
				Override(master.ServiceConfig{Status: env.Status})
			Expect(cfg.DB).To(BeIdenticalTo(env.DB))
			Expect(cfg.Status).To(BeIdenticalTo(env.Status))
			Expect(cfg.Validate()).To(Succeed())
		})
	})

	Describe("Retrieve", func() {
		It("Should match masters by interface", func(ctx SpecContext) {
			m := create(ctx, "eth0")
			create(ctx, "eth1")
			var got []master.Master
			Expect(svc.NewRetrieve().
				Where(master.MatchInterfaces("eth0")).
				Entries(&got).
				Exec(ctx, tx)).To(Succeed())
			Expect(got).To(HaveLen(1))
			Expect(got[0].Key).To(Equal(m.Key))
		})
	})

	Describe("Rack", func() {
		It("Should refuse to delete a rack that holds a master", func(ctx SpecContext) {
			r := rack.Rack{Name: "Bench"}
			Expect(env.Rack.NewWriter(tx).Create(ctx, &r)).To(Succeed())
			rackKey = r.Key
			m := create(ctx, "eth4")
			Expect(env.Rack.NewWriter(tx).Delete(ctx, nil, r.Key)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("because ethercat_master")),
			))
			var got master.Master
			Expect(svc.NewRetrieve().
				Where(master.MatchKeys(m.Key)).
				Entry(&got).
				Exec(ctx, tx)).To(Succeed())
			Expect(got.Rack).To(Equal(r.Key))
		})
	})

	Describe("Resources", func() {
		It("Should name each master by its name", func(ctx SpecContext) {
			m := create(ctx, "eth2")
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{m.ResourceID()})).
				To(Equal([]resource.Resource{{ID: m.ResourceID(), Name: m.Name}}))
		})

		It("Should reject a key that is not a UUID", func(ctx SpecContext) {
			Expect(svc.Resources().Retrieve(ctx, tx, []resource.ID{{
				Type: resource.TypeEtherCATMaster,
				Key:  "not-a-uuid",
			}})).Error().To(MatchError(validate.ErrValidation))
		})

		It("Should find a master by its name", func(ctx SpecContext) {
			m := create(ctx, "eth3")
			res := MustSucceed(svc.Resources().Search(
				ctx,
				tx,
				search.Query[resource.ID]{Term: m.Name, Limit: 10},
			))
			Expect(res.Keys).To(ContainElement(m.ResourceID()))
		})
	})

	Describe("Group", func() {
		It(
			"Should keep a master only in a group under its rack",
			func(ctx SpecContext) {
				r := create(ctx, "eth0")
				under := group.Group{
					Key:    uuid.New(),
					Name:   "Pumps",
					Parent: new(r.Rack.ResourceID()),
					Scope:  resource.TypeDevice,
				}
				top := group.Group{
					Key:   uuid.New(),
					Name:  "Top",
					Scope: resource.TypeDevice,
				}
				Expect(gorp.NewCreate[group.Key, *group.Group]().
					Entries(&[]*group.Group{&under, &top}).
					Exec(ctx, tx)).To(Succeed())
				move := func(g group.Key) error {
					act := master.NewSetAction(master.SetPayload{
						Path:  []string{"group"},
						Value: g,
					})
					return svc.NewWriter(tx).Apply(ctx, r.Key, act)
				}
				Expect(move(under.Key)).To(Succeed())
				var got master.Master
				Expect(svc.NewRetrieve().
					Where(master.MatchKeys(r.Key)).
					Entry(&got).
					Exec(ctx, tx)).To(Succeed())
				Expect(got.Group).To(Equal(&under.Key))
				other := rack.Rack{Name: "Bench"}
				Expect(env.Rack.NewWriter(tx).Create(ctx, &other)).To(Succeed())
				toOther := master.NewSetAction(master.SetPayload{
					Path:  []string{"rack"},
					Value: other.Key,
				})
				Expect(svc.NewWriter(tx).Apply(ctx, r.Key, toOther)).To(Succeed())
				got = master.Master{}
				Expect(svc.NewRetrieve().
					Where(master.MatchKeys(r.Key)).
					Entry(&got).
					Exec(ctx, tx)).To(Succeed())
				Expect(got.Group).To(BeNil())
				Expect(
					move(top.Key),
				).To(MatchError(ContainSubstring("does not sit under rack")))
				r.Key, r.Group = uuid.Nil(), &top.Key
				Expect(svc.NewWriter(tx).Create(ctx, &r)).
					To(MatchError(ContainSubstring("does not sit under rack")))
			},
		)
	})
})
