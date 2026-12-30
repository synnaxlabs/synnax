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
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/content"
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
		svc = MustOpen(master.OpenService(ctx, hardware.Config{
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

	Describe("Hash", func() {
		hash := func(
			ctx context.Context,
			key master.Key,
			positioned ...uuid.UUID,
		) string {
			GinkgoHelper()
			h := content.NewHash()
			Expect(svc.Hash(ctx, tx, &h, key, positioned...)).To(Succeed())
			return h.Sum()
		}
		apply := func(ctx context.Context, key master.Key, path string, value any) {
			GinkgoHelper()
			Expect(svc.NewWriter(tx).Apply(ctx, key, master.NewSetAction(
				master.SetPayload{Path: []string{path}, Value: value},
			))).To(Succeed())
		}

		It("Should read the master table", func() {
			Expect(master.HashedTables()).To(ConsistOf("ethercat_master"))
		})

		It("Should change with an edit to the interface", func(ctx SpecContext) {
			m := create(ctx, "eth0")
			before := hash(ctx, m.Key)
			apply(ctx, m.Key, "interface", "eth1")
			Expect(hash(ctx, m.Key)).ToNot(Equal(before))
		})

		It("Should not change with a rename or a new bus order", func(ctx SpecContext) {
			m := create(ctx, "eth0")
			before := hash(ctx, m.Key)
			apply(ctx, m.Key, "name", "Renamed")
			apply(ctx, m.Key, "slaves", []uuid.UUID{uuid.New()})
			Expect(hash(ctx, m.Key)).To(Equal(before))
		})

		It("Should change when a positioned slave moves on the bus", func(
			ctx SpecContext,
		) {
			m := create(ctx, "eth0")
			a, b, c := uuid.New(), uuid.New(), uuid.New()
			apply(ctx, m.Key, "slaves", []uuid.UUID{a, b})
			before := hash(ctx, m.Key, a)
			apply(ctx, m.Key, "slaves", []uuid.UUID{a, c, b})
			Expect(hash(ctx, m.Key, a)).To(Equal(before))
			apply(ctx, m.Key, "slaves", []uuid.UUID{b, a, c})
			Expect(hash(ctx, m.Key, a)).ToNot(Equal(before))
			apply(ctx, m.Key, "slaves", []uuid.UUID{b})
			Expect(hash(ctx, m.Key, a)).ToNot(Equal(before))
		})

		It("Should hash every missing master alike", func(ctx SpecContext) {
			m := create(ctx, "eth0")
			missing := hash(ctx, uuid.New())
			Expect(missing).To(Equal(hash(ctx, uuid.New())))
			Expect(missing).ToNot(Equal(hash(ctx, m.Key)))
		})
	})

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
			Expect(master.OpenService(ctx, hardware.Config{})).Error().
				To(MatchError(ContainSubstring("db: must be non-nil")))
		})

		It("Should reject a config missing the status service", func(ctx SpecContext) {
			Expect(master.OpenService(ctx, hardware.Config{DB: env.DB})).Error().
				To(MatchError(ContainSubstring("status: must be non-nil")))
		})

		It("Should let a later config override an earlier one", func() {
			cfg := hardware.Config{DB: env.DB}.
				Override(hardware.Config{Status: env.Status})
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

	racktestutil.DescribeGroups(
		"master",
		func() racktestutil.Groups[master.Key, master.Action] {
			return racktestutil.Groups[master.Key, master.Action]{
				Tx:    tx,
				Racks: env.Rack,
				Create: func(
					ctx context.Context,
					g *group.Key,
				) (master.Key, rack.Key, error) {
					e := master.Master{
						Rack:      rackKey,
						Name:      "EtherCAT",
						Interface: "eth0",
					}
					e.Group = g
					if err := svc.NewWriter(tx).Create(ctx, &e); err != nil {
						return master.Key{}, 0, err
					}
					return e.Key, e.Rack, nil
				},
				Apply: svc.NewWriter(tx).Apply,
				Set: func(path string, value any) master.Action {
					return master.NewSetAction(
						master.SetPayload{Path: []string{path}, Value: value},
					)
				},
				Group: func(ctx context.Context, key master.Key) *group.Key {
					GinkgoHelper()
					var m master.Master
					Expect(svc.NewRetrieve().
						Where(master.MatchKeys(key)).
						Entry(&m).
						Exec(ctx, tx)).To(Succeed())
					return m.Group
				},
			}
		},
	)
})
