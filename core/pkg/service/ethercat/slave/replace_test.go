// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package slave_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Replace", func() {
	var (
		masters   *master.Service
		svc       *slave.Service
		tx        gorp.Tx
		old, next slave.Slave
	)
	createBus := func(ctx context.Context, like slave.Slave, name string) master.Key {
		GinkgoHelper()
		m := master.Master{Rack: like.Rack, Name: name, Interface: name}
		Expect(masters.NewWriter(tx).Create(ctx, &m)).To(Succeed())
		return m.Key
	}
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServicesOn(ctx, db, node.Identity.HostKey)
		cfg := hardware.Config{DB: db, Status: env.Status}
		masters = MustOpen(master.OpenService(ctx, cfg))
		svc = MustOpen(slave.OpenService(ctx, cfg))
		tx = DeferClose(db.OpenTx())
		old = slave.Slave{
			Rack:        env.Rack.EmbeddedKey,
			Name:        "Pressures",
			Serial:      1001,
			VendorID:    2,
			ProductCode: 3102,
			Revision:    1,
			SwitchedAt:  new(telem.TimeStamp(5)),
		}
		old.Master = createBus(ctx, old, "bus_a")
		next = slave.Slave{
			Rack:        old.Rack,
			Master:      old.Master,
			Name:        "EL3102",
			Serial:      2002,
			VendorID:    2,
			ProductCode: 3102,
			Revision:    2,
			PDOs: slave.PDOs{Inputs: []slave.InputEntry{{
				Name:      "Value",
				PDOIndex:  0x1A00,
				Index:     0x6000,
				SubIndex:  0x11,
				BitLength: 16,
				DataType:  telem.Int16T,
			}}},
		}
	})
	create := func(ctx context.Context) {
		GinkgoHelper()
		w := svc.NewWriter(tx)
		Expect(w.Create(ctx, &old)).To(Succeed())
		Expect(w.Create(ctx, &next)).To(Succeed())
	}
	retrieve := func(ctx context.Context) []slave.Slave {
		GinkgoHelper()
		var slaves []slave.Slave
		Expect(svc.NewRetrieve().
			Where(slave.MatchKeys(old.Key, next.Key)).
			Entries(&slaves).
			Exec(ctx, tx)).To(Or(Succeed(), MatchError(query.ErrNotFound)))
		return slaves
	}

	It("Should give the slave the module of the replacement and delete it", func(
		ctx SpecContext,
	) {
		create(ctx)
		Expect(svc.NewWriter(tx).Replace(ctx, old.Key, next.Key)).To(Succeed())
		found := retrieve(ctx)
		Expect(found).To(HaveLen(1))
		Expect(found[0].Key).To(Equal(old.Key))
		Expect(found[0].Name).To(Equal("Pressures"))
		Expect(found[0].Serial).To(BeEquivalentTo(2002))
		Expect(found[0].Revision).To(BeEquivalentTo(2))
		Expect(found[0].PDOs.Inputs).To(Equal(next.PDOs.Inputs))
		Expect(found[0].SwitchedAt).To(BeNil())
	})

	DescribeTable("Should refuse the replacement and change nothing",
		func(
			ctx SpecContext,
			change func(context.Context),
			replacement func() slave.Key,
			message string,
		) {
			change(ctx)
			create(ctx)
			before := retrieve(ctx)
			Expect(svc.NewWriter(tx).Replace(ctx, old.Key, replacement())).
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			Expect(retrieve(ctx)).To(Equal(before))
		},
		Entry("When it is the same slave",
			func(context.Context) {},
			func() slave.Key { return old.Key },
			"must be another device",
		),
		Entry("When it is from another vendor",
			func(context.Context) { next.VendorID = 3 },
			func() slave.Key { return next.Key },
			"EL3102 must be the same model as Pressures",
		),
		Entry("When it is another product",
			func(context.Context) { next.ProductCode = 1008 },
			func() slave.Key { return next.Key },
			"EL3102 must be the same model as Pressures",
		),
		Entry("When it is on another bus",
			func(ctx context.Context) { next.Master = createBus(ctx, old, "bus_b") },
			func() slave.Key { return next.Key },
			"EL3102 must be on the same bus as Pressures",
		),
	)

	DescribeTable("Should return a not found error for a slave that does not exist",
		func(ctx SpecContext, keys func() (key, replacement slave.Key)) {
			create(ctx)
			key, replacement := keys()
			Expect(svc.NewWriter(tx).Replace(ctx, key, replacement)).
				To(MatchError(query.ErrNotFound))
		},
		Entry("When the slave to keep is missing",
			func() (slave.Key, slave.Key) { return uuid.New(), next.Key }),
		Entry("When the replacement is missing",
			func() (slave.Key, slave.Key) { return old.Key, uuid.New() }),
	)
})
