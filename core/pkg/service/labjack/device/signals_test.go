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
	"encoding/json/v2"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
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
		sets := env.OpenStreamer(ctx, "sy_labjack_device_set")
		deletes := env.OpenStreamer(ctx, "sy_labjack_device_delete")
		d := device.Device{
			Rack:       env.Rack.EmbeddedKey,
			Name:       "T7-0001",
			Serial:     470010001,
			Connection: device.ConnectionUSB,
			Model:      device.ModelT7,
			Ports:      device.Ports{Variant: device.T7Ports{}},
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		var res framer.StreamerResponse
		Eventually(sets.Outlet(), 5*time.Second).Should(Receive(&res))
		var written struct {
			Key uuid.UUID `json:"key"`
		}
		for sample := range res.Frame.SeriesAt(0).Samples() {
			Expect(json.Unmarshal(sample, &written)).To(Succeed())
		}
		Expect(written.Key).To(Equal(d.Key))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, d.Key)
		})).To(Succeed())
		Eventually(deletes.Outlet(), 5*time.Second).Should(Receive(&res))
		var removed []uuid.UUID
		for sample := range res.Frame.SeriesAt(0).Samples() {
			removed = append(removed, uuid.UUID(sample))
		}
		Expect(removed).To(ContainElement(d.Key))
	})

	It("Should publish create and dispatched actions with their dispatch key", func(
		ctx SpecContext,
	) {
		d := device.Device{
			Rack:       env.Rack.EmbeddedKey,
			Name:       "T7-0002",
			Serial:     470010002,
			Connection: device.ConnectionUSB,
			Model:      device.ModelT7,
			Ports:      device.Ports{Variant: device.T7Ports{}},
		}
		acts := env.OpenStreamer(ctx, "sy_labjack_device_action_set")
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, d.Key)
			})).To(Succeed())
		})
		type scopedFrame struct {
			Key         uuid.UUID `json:"key"`
			DispatchKey string    `json:"dispatch_key"`
			Actions     []struct {
				Type string `json:"type"`
			} `json:"actions"`
		}
		receive := func() scopedFrame {
			GinkgoHelper()
			var res framer.StreamerResponse
			Eventually(acts.Outlet(), 5*time.Second).Should(Receive(&res))
			var scoped scopedFrame
			for sample := range res.Frame.SeriesAt(0).Samples() {
				Expect(json.Unmarshal(sample, &scoped)).To(Succeed())
			}
			return scoped
		}
		created := receive()
		Expect(created.Key).To(Equal(d.Key))
		Expect(created.Actions).To(HaveLen(1))
		Expect(created.Actions[0].Type).To(Equal("create"))
		apply := func(name string) error {
			return env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).WithDispatchKey("dk-1").Apply(
					ctx,
					d.Key,
					device.NewSetAction(device.SetPayload{
						Path:  []string{"name"},
						Value: name,
					}),
				)
			})
		}
		Expect(apply("")).To(MatchError(ContainSubstring("name")))
		Consistently(acts.Outlet(), 500*time.Millisecond).ShouldNot(Receive())
		Expect(apply("Renamed")).To(Succeed())
		applied := receive()
		Expect(applied.Key).To(Equal(d.Key))
		Expect(applied.DispatchKey).To(Equal("dk-1"))
	})
})
