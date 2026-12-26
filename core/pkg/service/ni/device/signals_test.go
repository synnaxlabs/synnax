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
	"encoding/json/jsontext"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env      *svctestutil.Signals
		projects *project.Service
		chassisS *chassis.Service
		svc      *device.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		projects = MustOpen(project.OpenService(ctx, project.ServiceConfig{
			DB: env.Node.DB,
		}))
		chassisS = MustOpen(chassis.OpenService(ctx, hardware.Config{
			DB:     env.Node.DB,
			Status: env.Status,
		}))
		svc = MustOpen(device.OpenService(ctx, hardware.Config{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		chassisS.OnProjectSet(svc.FollowChassis)
		env.Run()
	})

	newDevice := func() device.Device {
		return device.Device{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "PXI-6255",
			ResourceName: "Mod2",
			Model:        "PXI-6255",
		}
	}

	svctestutil.ItPublishesEntries(
		"device",
		func() svctestutil.Entries[device.Device, device.Action, device.Writer] {
			return svctestutil.Entries[device.Device, device.Action, device.Writer]{
				Signals:   env,
				Channel:   "sy_ni_device",
				NewWriter: svc.NewWriter,
				New:       newDevice,
				SetName: func(name string) device.Action {
					return device.NewSetAction(
						device.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)

	It("Should publish the project that a device takes from its chassis", func(
		ctx SpecContext,
	) {
		p := project.Project{Name: "stand_3"}
		c := chassis.Chassis{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "PXIe-1071",
			Serial:       "01A2B3C4",
			ResourceName: "Chassis1",
			Model:        "PXIe-1071",
		}
		d := newDevice()
		acts := env.OpenStreamer(ctx, "sy_ni_device_action_set")
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := projects.NewWriter(tx).Create(ctx, &p); err != nil {
				return err
			}
			c.Project = &p.Key
			if err := chassisS.NewWriter(tx).Create(ctx, &c); err != nil {
				return err
			}
			return svc.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return chassisS.NewWriter(tx).Delete(ctx, c.Key)
			})).To(Succeed())
		})
		// The Core publishes the create after the commit, so read it before the edit.
		Eventually(func() uuid.UUID { return svctestutil.ReceiveSetKey(acts) }).
			Should(Equal(d.Key))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).WithDispatchKey("dk-1").Apply(
				ctx,
				d.Key,
				device.NewSetAction(
					device.SetPayload{Path: []string{"chassis"}, Value: c.Key},
				),
			)
		})).To(Succeed())
		// The frame holds the batch of the edit and then the batch of the Core, and
		// ReceiveJSON returns the last one.
		added := svctestutil.ReceiveJSON[struct {
			Key         device.Key       `json:"key"`
			DispatchKey string           `json:"dispatch_key"`
			Actions     []jsontext.Value `json:"actions"`
		}](acts)
		Expect(added.Key).To(Equal(d.Key))
		Expect(added.DispatchKey).To(BeEmpty())
		Expect(added.Actions).To(HaveLen(1))
		Expect(string(added.Actions[0])).To(SatisfyAll(
			ContainSubstring(`"project"`),
			ContainSubstring(p.Key.String()),
		))
	})

	It("Should publish the project of a device that moves with its chassis", func(
		ctx SpecContext,
	) {
		p := project.Project{Name: "stand_3"}
		c := chassis.Chassis{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "PXIe-1071",
			Serial:       "01A2B3C4",
			ResourceName: "Chassis1",
			Model:        "PXIe-1071",
		}
		d := newDevice()
		acts := env.OpenStreamer(ctx, "sy_ni_device_action_set")
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := projects.NewWriter(tx).Create(ctx, &p); err != nil {
				return err
			}
			if err := chassisS.NewWriter(tx).Create(ctx, &c); err != nil {
				return err
			}
			d.Chassis = &c.Key
			return svc.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return chassisS.NewWriter(tx).Delete(ctx, c.Key)
			})).To(Succeed())
		})
		// The Core publishes the create after the commit, so read it before the edit.
		Eventually(func() uuid.UUID { return svctestutil.ReceiveSetKey(acts) }).
			Should(Equal(d.Key))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return chassisS.NewWriter(tx).Apply(ctx, c.Key, chassis.NewSetAction(
				chassis.SetPayload{Path: []string{"project"}, Value: p.Key},
			))
		})).To(Succeed())
		moved := svctestutil.ReceiveJSON[struct {
			Key     device.Key       `json:"key"`
			Actions []jsontext.Value `json:"actions"`
		}](acts)
		Expect(moved.Key).To(Equal(d.Key))
		Expect(moved.Actions).To(HaveLen(1))
		Expect(string(moved.Actions[0])).To(SatisfyAll(
			ContainSubstring(`"project"`),
			ContainSubstring(p.Key.String()),
		))
	})

	It("Should publish a create when a channel that a device holds is deleted", func(
		ctx SpecContext,
	) {
		svctestutil.ExpectCreateOnChannelDelete(
			ctx,
			env,
			"sy_ni_device_action_set",
			func(ch channel.Key) *device.Device {
				d := newDevice()
				d.Key = uuid.New()
				d.AnalogInput.Channels = map[uint16]channel.Key{0: ch}
				return &d
			},
		)
	})
})
