// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package chassis_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env *svctestutil.Signals
		svc *chassis.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		svc = MustOpen(chassis.OpenService(ctx, chassis.ServiceConfig{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
	})

	It("Should publish chassis sets and deletes", func(ctx SpecContext) {
		sets := env.OpenStreamer(ctx, "sy_ni_chassis_set")
		deletes := env.OpenStreamer(ctx, "sy_ni_chassis_delete")
		d := chassis.Chassis{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "PXIe-1071",
			ResourceName: "PXI1",
			Model:        "PXIe-1071",
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		Expect(svctestutil.ReceiveSetKey(sets)).To(Equal(d.Key))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, d.Key)
		})).To(Succeed())
		Expect(svctestutil.ReceiveDeletedKeys(deletes)).
			To(ContainElement(d.Key))
	})

	It("Should broadcast the create action and each dispatch", func(ctx SpecContext) {
		acts := env.OpenStreamer(ctx, "sy_ni_chassis_action_set")
		c := chassis.Chassis{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "PXIe-1071",
			ResourceName: "PXI2",
			Model:        "PXIe-1071",
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &c)
		})).To(Succeed())
		next := func() actions.Scoped[chassis.Key, chassis.Action] {
			GinkgoHelper()
			return svctestutil.ReceiveJSON[actions.Scoped[chassis.Key, chassis.Action]](
				acts,
			)
		}
		created := next()
		Expect(created.Key).To(Equal(c.Key))
		Expect(created.Actions).To(HaveLen(1))
		Expect(created.Actions[0].Create.Chassis.Name).To(Equal("PXIe-1071"))
		rename := chassis.NewSetAction(chassis.SetPayload{
			Path:  []string{"name"},
			Value: "Bench",
		})
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).WithDispatchKey("dk").Apply(ctx, c.Key, rename)
		})).To(Succeed())
		dispatched := next()
		Expect(dispatched.Key).To(Equal(c.Key))
		Expect(dispatched.DispatchKey).To(Equal("dk"))
		Expect(dispatched.Actions).To(HaveLen(1))
		Expect(dispatched.Actions[0].Set.Path).To(Equal([]string{"name"}))
	})
})
