// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package socket_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env *svctestutil.Signals
		svc *socket.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		svc = MustOpen(socket.OpenService(ctx, hardware.Config{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
	})

	newSocket := func() socket.Socket {
		return socket.Socket{
			Rack:   env.Rack.EmbeddedKey,
			Name:   "Telemetry downlink",
			Local:  net.BindAddress{Port: new(uint16(5020))},
			Remote: &net.Endpoint{Host: "10.0.0.5", Port: 6000},
		}
	}

	svctestutil.ItPublishesEntries(
		"socket",
		func() svctestutil.Entries[socket.Socket, socket.Action, socket.Writer] {
			return svctestutil.Entries[socket.Socket, socket.Action, socket.Writer]{
				Signals:   env,
				Channel:   "sy_udp_socket",
				NewWriter: svc.NewWriter,
				New:       newSocket,
				SetName: func(name string) socket.Action {
					return socket.NewSetAction(
						socket.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)

	It("Should publish a create when a channel that a socket holds is deleted", func(
		ctx SpecContext,
	) {
		svctestutil.ExpectCreateOnChannelDelete(
			ctx,
			env,
			"sy_udp_socket_action_set",
			func(ch channel.Key) *socket.Socket {
				s := newSocket()
				s.Key = uuid.New()
				s.Writes = map[string]socket.WriteChannel{"m#s": {Channel: ch}}
				return &s
			},
		)
	})
})
