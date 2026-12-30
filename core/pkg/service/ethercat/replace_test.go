// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ethercat_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Replace", func() {
	var (
		svc              *ethercat.Service
		tx               gorp.Tx
		bus              master.Master
		old, next, third slave.Slave
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		svc = MustOpen(ethercat.OpenService(ctx, ethercat.ServiceConfig{
			DB:     env.DB,
			Status: env.Status,
			Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: env.DB})),
		}))
		tx = DeferClose(env.DB.OpenTx())
		bus = master.Master{
			Rack:      env.Rack.EmbeddedKey,
			Name:      "Bus",
			Interface: "eth0",
		}
		Expect(svc.Masters.NewWriter(tx).Create(ctx, &bus)).To(Succeed())
		newSlave := func(name string, serial uint64) slave.Slave {
			return slave.Slave{
				Rack:        bus.Rack,
				Master:      bus.Key,
				Name:        name,
				Serial:      serial,
				VendorID:    2,
				ProductCode: 3102,
				Revision:    1,
			}
		}
		old = newSlave("Pressures", 1001)
		old.SwitchedAt = new(telem.TimeStamp(5))
		next = newSlave("EL3102", 2002)
		next.Revision = 2
		third = newSlave("Temperatures", 3003)
	})
	create := func(ctx context.Context) {
		GinkgoHelper()
		w := svc.Slaves.NewWriter(tx)
		for _, sl := range []*slave.Slave{&old, &next, &third} {
			Expect(w.Create(ctx, sl)).To(Succeed())
		}
	}
	setOrder := func(ctx context.Context, order ...slave.Key) {
		GinkgoHelper()
		Expect(svc.Masters.NewWriter(tx).Apply(ctx, bus.Key, master.NewSetAction(
			master.SetPayload{Path: []string{"slaves"}, Value: order},
		))).To(Succeed())
	}
	order := func(ctx context.Context) []uuid.UUID {
		GinkgoHelper()
		var m master.Master
		Expect(svc.Masters.NewRetrieve().
			Where(master.MatchKeys(bus.Key)).
			Entry(&m).
			Exec(ctx, tx)).To(Succeed())
		return m.Slaves
	}
	retrieve := func(ctx context.Context) []slave.Slave {
		GinkgoHelper()
		var slaves []slave.Slave
		Expect(svc.Slaves.NewRetrieve().Entries(&slaves).Exec(ctx, tx)).To(Succeed())
		return slaves
	}

	It("Should give the slave the module of the replacement and delete it", func(
		ctx SpecContext,
	) {
		create(ctx)
		setOrder(ctx, third.Key, next.Key)
		Expect(svc.Replace(ctx, tx, old.Key, next.Key)).To(Succeed())
		slaves := retrieve(ctx)
		Expect(slaves).To(HaveLen(2))
		found := slaves[0]
		if found.Key == third.Key {
			found = slaves[1]
		}
		Expect(found.Key).To(Equal(old.Key))
		Expect(found.Name).To(Equal("Pressures"))
		Expect(found.Serial).To(BeEquivalentTo(2002))
		Expect(found.Revision).To(BeEquivalentTo(2))
		Expect(found.SwitchedAt).To(BeNil())
		Expect(order(ctx)).To(Equal([]uuid.UUID{third.Key, old.Key}))
	})

	It("Should hold the slave once in a bus order that already held it", func(
		ctx SpecContext,
	) {
		create(ctx)
		setOrder(ctx, old.Key, next.Key, third.Key)
		Expect(svc.Replace(ctx, tx, old.Key, next.Key)).To(Succeed())
		Expect(order(ctx)).To(Equal([]uuid.UUID{old.Key, third.Key}))
	})

	It("Should keep a bus order that does not hold the replacement", func(
		ctx SpecContext,
	) {
		create(ctx)
		setOrder(ctx, third.Key)
		Expect(svc.Replace(ctx, tx, old.Key, next.Key)).To(Succeed())
		Expect(order(ctx)).To(Equal([]uuid.UUID{third.Key}))
	})

	It("Should name every difference in one error and change nothing", func(
		ctx SpecContext,
	) {
		other := master.Master{Rack: bus.Rack, Name: "Other", Interface: "eth1"}
		Expect(svc.Masters.NewWriter(tx).Create(ctx, &other)).To(Succeed())
		next.ProductCode, next.Master = 1008, other.Key
		create(ctx)
		Expect(svc.Replace(ctx, tx, old.Key, next.Key)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("EL3102 must be the same model as Pressures")),
			MatchError(ContainSubstring("EL3102 must be on the same bus as Pressures")),
		))
		Expect(retrieve(ctx)).To(HaveLen(3))
	})

	Describe("SlavesOnBus", func() {
		It("Should return each slave on the bus of the slave", func(ctx SpecContext) {
			other := master.Master{Rack: bus.Rack, Name: "Other", Interface: "eth1"}
			Expect(svc.Masters.NewWriter(tx).Create(ctx, &other)).To(Succeed())
			third.Master = other.Key
			create(ctx)
			Expect(svc.SlavesOnBus(ctx, tx, old.Key)).
				To(ConsistOf(old.ResourceID(), next.ResourceID()))
			Expect(svc.SlavesOnBus(ctx, tx, third.Key)).
				To(ConsistOf(third.ResourceID()))
		})

		It("Should return a not found error for a slave that does not exist", func(
			ctx SpecContext,
		) {
			Expect(svc.SlavesOnBus(ctx, tx, uuid.New())).Error().
				To(MatchError(query.ErrNotFound))
		})
	})
})
