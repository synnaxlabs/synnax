// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env *svctestutil.Signals
		svc *server.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		svc = MustOpen(server.OpenService(ctx, hardware.Config{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
	})

	newServer := func() server.Server {
		return server.Server{
			Rack:          env.Rack.EmbeddedKey,
			Name:          "Boiler PLC",
			Connection:    tcp("boiler"),
			RequestPolicy: requestPolicy(),
		}
	}

	svctestutil.ItPublishesEntries(
		"server",
		func() svctestutil.Entries[server.Server, server.Action, server.Writer] {
			return svctestutil.Entries[server.Server, server.Action, server.Writer]{
				Signals:   env,
				Channel:   "sy_modbus_server",
				NewWriter: svc.NewWriter,
				New:       newServer,
				SetName: func(name string) server.Action {
					return server.NewSetAction(
						server.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)
})
