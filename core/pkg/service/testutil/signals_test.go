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
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", func() {
	It("Should stream the changes that a service publishes", func(ctx SpecContext) {
		env := testutil.OpenSignals(ctx)
		svc := MustOpen(device.OpenService(ctx, hardware.Config{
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

	It("Should expect a create when a held channel is deleted", func(ctx SpecContext) {
		env := testutil.OpenSignals(ctx)
		MustOpen(device.OpenService(ctx, hardware.Config{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
		testutil.ExpectCreateOnChannelDelete(
			ctx,
			env,
			"sy_labjack_device_action_set",
			func(ch channel.Key) *device.Device {
				return &device.Device{
					Key:        uuid.New(),
					Rack:       env.Rack.EmbeddedKey,
					Name:       "T7-0001",
					Serial:     470010001,
					Connection: device.ConnectionUSB,
					Model:      device.ModelT7,
					Ports: device.Ports{Variant: device.T7Ports{
						AnalogInput: map[device.T7AnalogInputPort]channel.Key{
							device.T7AnalogInputPortAin0: ch,
						},
					}},
				}
			},
		)
	})

	It("Should stream each key given to OpenStreamer", func(ctx SpecContext) {
		env := testutil.OpenSignals(ctx)
		svc := MustOpen(device.OpenService(ctx, hardware.Config{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
		var chs []channel.Channel
		Expect(env.Channel.NewRetrieve().
			Where(channel.MatchNames(
				"sy_labjack_device_set",
				"sy_labjack_device_action_set",
			)).
			Entries(&chs).
			Exec(ctx, env.Node.DB)).To(Succeed())
		Expect(chs).To(HaveLen(2))
		responses := testutil.OpenStreamer(ctx, env.Framer, chs[0].Key(), chs[1].Key())
		d := device.Device{
			Rack:       env.Rack.EmbeddedKey,
			Name:       "T7-0004",
			Serial:     470010004,
			Connection: device.ConnectionUSB,
			Model:      device.ModelT7,
			Ports:      device.Ports{Variant: device.T7Ports{}},
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		var res framer.StreamerResponse
		Eventually(responses.Outlet(), 5*time.Second).Should(Receive(&res))
		Expect(res.Frame.KeysSlice()).To(ConsistOf(chs[0].Key(), chs[1].Key()))
	})

	It("Should expect the create and dispatched actions of a service", func(
		ctx SpecContext,
	) {
		env := testutil.OpenSignals(ctx)
		svc := MustOpen(device.OpenService(ctx, hardware.Config{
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

var _ = Describe("ItPublishesEntries", Ordered, func() {
	var (
		env *testutil.Signals
		svc *device.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = testutil.OpenSignals(ctx)
		svc = MustOpen(device.OpenService(ctx, hardware.Config{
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
