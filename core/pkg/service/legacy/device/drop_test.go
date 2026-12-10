// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device_test

import (
	"bytes"
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// failingTx fails each Delete of a key that deletes holds, and each iterator whose
// lower bound iters holds.
type failingTx struct {
	gorp.Tx
	deletes func(key []byte) bool
	iters   func(key []byte) bool
}

var errInjected = errors.New("injected")

func (t failingTx) Delete(ctx context.Context, key []byte) error {
	if t.deletes(key) {
		return errInjected
	}
	return t.Tx.Delete(ctx, key)
}

func (t failingTx) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	if t.iters(opts.LowerBound) {
		return nil, errInjected
	}
	return t.Tx.OpenIterator(opts)
}

func always([]byte) bool { return true }

func never([]byte) bool { return false }

func isQuarantine(key []byte) bool {
	return bytes.HasPrefix(key, []byte("sy_device_quarantine/"))
}

var _ = Describe("DropMigration", func() {
	var (
		ddb      *gorp.DB
		svc      *device.Service
		stat     *status.Service
		policies *policy.Service
		rackKey  rack.Key
		pol      policy.Policy
		all      = resource.ID{Type: resource.TypeDevice}
		rackID   = resource.ID{Type: resource.TypeRack}
	)
	create := func(ctx SpecContext, key device.Key, mk string) {
		GinkgoHelper()
		d := device.Device{
			Key:        key,
			Rack:       rackKey,
			Name:       key,
			Make:       mk,
			Model:      "Model",
			Location:   "dev1",
			Properties: msgpack.EncodedJSON{},
		}
		Expect(ddb.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
	}
	run := func(ctx SpecContext, keep ...string) {
		GinkgoHelper()
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         ddb,
			Namespace:  "drop_spec",
			Migrations: []gorp.Migration{svc.DropMigration(policies, keep...)},
		})).To(Succeed())
	}
	exists := func(ctx SpecContext, key device.Key) bool {
		GinkgoHelper()
		return MustSucceed(svc.NewRetrieve().
			Where(device.MatchKeys(key)).
			Exists(ctx, ddb))
	}
	objects := func(ctx SpecContext) []resource.ID {
		GinkgoHelper()
		var got policy.Policy
		Expect(policies.NewRetrieve().
			Where(policy.MatchKeys(pol.Key)).
			Entry(&got).
			Exec(ctx, ddb)).To(Succeed())
		return got.Objects
	}
	BeforeEach(func(ctx SpecContext) {
		ddb = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(ddb.Run)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: ddb}))
		stat = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: ddb}))
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: ddb}))
		racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         ddb,
			HostKey:    1,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, ddb, roles)),
		}))
		rackKey = racks.EmbeddedKey
		svc = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     ddb,
			Status: stat,
			Rack:   racks,
		}))
		policies = MustOpen(policy.OpenService(ctx, policy.ServiceConfig{
			DB:   ddb,
			Role: roles,
		}))
		r := role.Role{Name: "Operator"}
		Expect(ddb.WithTx(ctx, func(tx gorp.Tx) error {
			return roles.NewWriter(tx, true).Create(ctx, &r)
		})).To(Succeed())
		pol = policy.Policy{
			Name: "Devices",
			Role: r.Key,
			Objects: []resource.ID{
				device.ResourceID("acme"),
				device.ResourceID("bus"),
				device.ResourceID("gone"),
				all,
				rackID,
			},
			Actions: []access.Action{access.ActionRetrieve},
		}
		Expect(ddb.WithTx(ctx, func(tx gorp.Tx) error {
			return policies.NewWriter(tx, true).Create(ctx, &pol)
		})).To(Succeed())
		create(ctx, "acme", "Acme")
		create(ctx, "bus", "can")
	})

	It("Should delete each device and its status", func(ctx SpecContext) {
		run(ctx)
		Expect(exists(ctx, "acme")).To(BeFalse())
		Expect(exists(ctx, "bus")).To(BeFalse())
		var owned []status.Status[any]
		Expect(stat.NewRetrieve[any]().
			Where(status.MatchOwners[any](device.ResourceID("acme"))).
			Entries(&owned).
			Exec(ctx, ddb)).To(Succeed())
		Expect(owned).To(BeEmpty())
	})

	It("Should keep the devices of a kept make", func(ctx SpecContext) {
		run(ctx, "can")
		Expect(exists(ctx, "acme")).To(BeFalse())
		Expect(exists(ctx, "bus")).To(BeTrue())
	})

	It("Should remove each keyed device object but the kept ones", func(
		ctx SpecContext,
	) {
		run(ctx, "can")
		Expect(objects(ctx)).To(Equal([]resource.ID{
			device.ResourceID("bus"),
			all,
			rackID,
		}))
	})

	It("Should not change a policy with no keyed device objects", func(
		ctx SpecContext,
	) {
		other := policy.Policy{
			Name:    "Racks",
			Role:    pol.Role,
			Objects: []resource.ID{rackID, all},
			Actions: []access.Action{access.ActionRetrieve},
		}
		Expect(ddb.WithTx(ctx, func(tx gorp.Tx) error {
			return policies.NewWriter(tx, true).Create(ctx, &other)
		})).To(Succeed())
		run(ctx)
		var got policy.Policy
		Expect(policies.NewRetrieve().
			Where(policy.MatchKeys(other.Key)).
			Entry(&got).
			Exec(ctx, ddb)).To(Succeed())
		Expect(got.Objects).To(Equal([]resource.ID{rackID, all}))
	})

	DescribeTable("Should return the error of a failed read or write", func(
		ctx SpecContext,
		tx func(gorp.Tx) failingTx,
	) {
		Expect(ddb.Set(ctx, []byte("sy_device_quarantine/old"), []byte("{}"))).
			To(Succeed())
		base := ddb.OpenTx()
		defer func() { Expect(base.Close()).To(Succeed()) }()
		Expect(svc.DropMigration(policies).Run(
			ctx,
			tx(base),
			alamos.Instrumentation{},
		)).To(MatchError(errInjected))
	},
		Entry("on a device read", func(base gorp.Tx) failingTx {
			return failingTx{Tx: base, deletes: never, iters: always}
		}),
		Entry("on a device delete", func(base gorp.Tx) failingTx {
			return failingTx{Tx: base, deletes: always, iters: never}
		}),
		Entry("on a quarantine read", func(base gorp.Tx) failingTx {
			return failingTx{Tx: base, deletes: never, iters: isQuarantine}
		}),
		Entry("on a quarantine delete", func(base gorp.Tx) failingTx {
			return failingTx{Tx: base, deletes: isQuarantine, iters: never}
		}),
	)

	It(
		"Should delete each device copy that an earlier build staged",
		func(ctx SpecContext) {
			key := []byte("sy_device_quarantine/old")
			Expect(ddb.Set(ctx, key, []byte("{}"))).To(Succeed())
			run(ctx)
			Expect(ddb.Get(key)).Error().To(MatchError(query.ErrNotFound))
		},
	)
})
