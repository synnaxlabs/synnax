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
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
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
		secrets := secrettestutil.OpenService(
			ctx,
			env.Node.DB,
			secret.ServiceConfig{EncryptionKey: secretsKey},
		)
		svc = MustOpen(server.OpenService(ctx, server.ServiceConfig{
			DB:     env.Node.DB,
			Status: env.Status,
			Secret: secrets,
			Certificate: openCertificates(
				ctx,
				env.Node.DB,
				secrets,
				env.Status,
				env.Rack.EmbeddedKey,
			),
			Signals: env.Provider,
		}))
		env.Run()
	})

	svctestutil.ItPublishesEntries(
		"server",
		func() svctestutil.Entries[server.Server, server.Action, server.Writer] {
			return svctestutil.Entries[server.Server, server.Action, server.Writer]{
				Signals:   env,
				Channel:   "sy_http_server",
				NewWriter: svc.NewWriter,
				New: func() server.Server {
					var s server.Server
					s.SetDefaults()
					s.Rack = env.Rack.EmbeddedKey
					s.Name = "Weather API"
					s.Address.Host = "weather.example.com"
					return s
				},
				SetName: func(name string) server.Action {
					return server.NewSetAction(
						server.SetPayload{Path: []string{"name"}, Value: name},
					)
				},
			}
		},
	)
})
