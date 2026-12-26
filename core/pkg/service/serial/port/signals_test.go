// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package port_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env *svctestutil.Signals
		svc *port.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		svc = MustOpen(port.OpenService(ctx, hardware.Config{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
	})

	newPort := func() port.Port {
		return port.Port{
			Rack: env.Rack.EmbeddedKey,
			Name: "GPS receiver",
			Path: "/dev/ttyUSB0",
			Line: port.Line{
				BaudRate:    9600,
				DataBits:    8,
				Parity:      port.ParityNone,
				StopBits:    port.StopBitsOne,
				FlowControl: port.FlowControlNone,
			},
		}
	}

	svctestutil.ItPublishesEntries(
		"port",
		func() svctestutil.Entries[port.Port, port.Action, port.Writer] {
			return svctestutil.Entries[port.Port, port.Action, port.Writer]{
				Signals:   env,
				Channel:   "sy_serial_port",
				NewWriter: svc.NewWriter,
				New:       newPort,
				SetName: func(name string) port.Action {
					return port.NewSetAction(
						port.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)

	It("Should publish a create when a channel that a port holds is deleted", func(
		ctx SpecContext,
	) {
		svctestutil.ExpectCreateOnChannelDelete(
			ctx,
			env,
			"sy_serial_port_action_set",
			func(ch channel.Key) *port.Port {
				p := newPort()
				p.Key = uuid.New()
				p.Writes = map[string]port.WriteChannel{"m#s": {Channel: ch}}
				return &p
			},
		)
	})
})
