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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env *svctestutil.Signals
		svc *device.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		svc = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
	})

	It("Should publish device sets and deletes", func(ctx SpecContext) {
		sets := env.OpenStreamer(ctx, "sy_ni_device_set")
		deletes := env.OpenStreamer(ctx, "sy_ni_device_delete")
		d := device.Device{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "PXI-6255",
			ResourceName: "Mod1",
			Model:        "PXI-6255",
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
		acts := env.OpenStreamer(ctx, "sy_ni_device_action_set")
		d := device.Device{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "PXI-6255",
			ResourceName: "Mod2",
			Model:        "PXI-6255",
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		next := func() actions.Scoped[device.Key, device.Action] {
			GinkgoHelper()
			return svctestutil.ReceiveJSON[actions.Scoped[device.Key, device.Action]](
				acts,
			)
		}
		created := next()
		Expect(created.Key).To(Equal(d.Key))
		Expect(created.Actions).To(HaveLen(1))
		Expect(created.Actions[0].Create.Device.Name).To(Equal("PXI-6255"))
		rename := device.NewSetAction(device.SetPayload{
			Path:  []string{"name"},
			Value: "Thermocouples",
		})
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).WithDispatchKey("dk").Apply(ctx, d.Key, rename)
		})).To(Succeed())
		dispatched := next()
		Expect(dispatched.Key).To(Equal(d.Key))
		Expect(dispatched.DispatchKey).To(Equal("dk"))
		Expect(dispatched.Actions).To(HaveLen(1))
		Expect(dispatched.Actions[0].Set.Path).To(Equal([]string{"name"}))
	})
})
