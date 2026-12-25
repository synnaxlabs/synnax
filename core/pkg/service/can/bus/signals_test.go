// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bus_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env *svctestutil.Signals
		svc *bus.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		svc = MustOpen(bus.OpenService(ctx, hardware.Config{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
	})

	newBus := func() bus.Bus {
		return bus.Bus{
			Rack:    env.Rack.EmbeddedKey,
			Name:    "Engine bus",
			Adapter: bus.Adapter{Variant: bus.SocketcanAdapter{Interface: "can0"}},
			Bitrate: 500000,
		}
	}

	svctestutil.ItPublishesEntries(
		"bus",
		func() svctestutil.Entries[bus.Bus, bus.Action, bus.Writer] {
			return svctestutil.Entries[bus.Bus, bus.Action, bus.Writer]{
				Signals:   env,
				Channel:   "sy_can_bus",
				NewWriter: svc.NewWriter,
				New:       newBus,
				SetName: func(name string) bus.Action {
					return bus.NewSetAction(
						bus.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)

	It("Should publish a create when a channel that a bus holds is deleted", func(
		ctx SpecContext,
	) {
		svctestutil.ExpectCreateOnChannelDelete(
			ctx,
			env,
			"sy_can_bus_action_set",
			func(ch channel.Key) *bus.Bus {
				b := newBus()
				b.Key = uuid.New()
				b.Writes = map[string]bus.WriteChannel{"m#s": {Channel: ch}}
				return &b
			},
		)
	})
})
