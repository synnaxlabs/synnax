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
		svc = MustOpen(device.OpenService(ctx, hardware.Config{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
	})

	newDevice := func() device.Device {
		return device.Device{
			Rack:       env.Rack.EmbeddedKey,
			Name:       "T7-0001",
			Serial:     470010001,
			Connection: device.ConnectionUSB,
			Model:      device.ModelT7,
			Ports:      device.Ports{Variant: device.T7Ports{}},
		}
	}

	svctestutil.ItPublishesEntries(
		"device",
		func() svctestutil.Entries[device.Device, device.Action, device.Writer] {
			return svctestutil.Entries[device.Device, device.Action, device.Writer]{
				Signals:   env,
				Channel:   "sy_labjack_device",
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
			"sy_labjack_device_action_set",
			func(ch channel.Key) *device.Device {
				d := newDevice()
				d.Key = uuid.New()
				d.Ports.Variant = device.T7Ports{
					AnalogInput: map[device.T7AnalogInputPort]channel.Key{
						device.T7AnalogInputPortAin0: ch,
					},
				}
				return &d
			},
		)
	})
})
