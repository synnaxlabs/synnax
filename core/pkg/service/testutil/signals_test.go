// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", func() {
	It("Should stream the changes that a service publishes", func(ctx SpecContext) {
		env := testutil.OpenSignals(ctx)
		svc := MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
		sets := env.OpenStreamer(ctx, "sy_labjack_device_set")
		deletes := env.OpenStreamer(ctx, "sy_labjack_device_delete")
		acts := env.OpenStreamer(ctx, "sy_labjack_device_action_set")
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
		Expect(testutil.ReceiveSetKey(sets)).To(Equal(d.Key))
		created := testutil.ReceiveJSON[struct {
			Key     uuid.UUID `json:"key"`
			Actions []struct {
				Type string `json:"type"`
			} `json:"actions"`
		}](acts)
		Expect(created.Key).To(Equal(d.Key))
		Expect(created.Actions).To(HaveExactElements(HaveField("Type", "create")))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, d.Key)
		})).To(Succeed())
		Expect(testutil.ReceiveDeletedKeys(deletes)).To(Equal([]uuid.UUID{d.Key}))
	})

	It("Should expect the create and dispatched actions of a service", func(
		ctx SpecContext,
	) {
		env := testutil.OpenSignals(ctx)
		svc := MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
		acts := env.OpenStreamer(ctx, "sy_labjack_device_action_set")
		d := device.Device{
			Rack:       env.Rack.EmbeddedKey,
			Name:       "T7-0002",
			Serial:     470010002,
			Connection: device.ConnectionUSB,
			Model:      device.ModelT7,
			Ports:      device.Ports{Variant: device.T7Ports{}},
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		testutil.ExpectDispatchedActions(acts, d.Key, func(name string) error {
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
		})
		var renamed device.Device
		Expect(svc.NewRetrieve().
			Where(device.MatchKeys(d.Key)).
			Entry(&renamed).
			Exec(ctx, env.Node.DB)).To(Succeed())
		Expect(renamed.Name).To(Equal("Renamed"))
	})
})

var _ = Describe("ItPublishesEntries", Ordered, ContinueOnFailure, func() {
	var (
		env *testutil.Signals
		svc *device.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = testutil.OpenSignals(ctx)
		svc = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
	})
	testutil.ItPublishesEntries(
		"device",
		func() testutil.Entries[device.Device, device.Action, device.Writer] {
			return testutil.Entries[device.Device, device.Action, device.Writer]{
				Signals:   env,
				Channel:   "sy_labjack_device",
				NewWriter: svc.NewWriter,
				New: func() device.Device {
					return device.Device{
						Rack:       env.Rack.EmbeddedKey,
						Name:       "T7-0003",
						Serial:     470010003,
						Connection: device.ConnectionUSB,
						Model:      device.ModelT7,
						Ports:      device.Ports{Variant: device.T7Ports{}},
					}
				},
				SetName: func(name string) device.Action {
					return device.NewSetAction(
						device.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)
})
