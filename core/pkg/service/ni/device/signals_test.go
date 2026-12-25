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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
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
		svc = MustOpen(device.OpenService(ctx, hardware.Config{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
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
