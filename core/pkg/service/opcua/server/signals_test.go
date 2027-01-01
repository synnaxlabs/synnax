// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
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
		secrets := secrettestutil.OpenService(ctx, env.Node.DB)
		svc = MustOpen(server.OpenService(ctx, server.ServiceConfig{
			DB:     env.Node.DB,
			Status: env.Status,
			Certificate: MustOpen(
				certificate.OpenService(ctx, certificate.ServiceConfig{
					DB:      env.Node.DB,
					Secret:  secrets,
					Status:  env.Status,
					Rack:    env.Rack.EmbeddedKey,
					HostKey: env.Node.Identity.HostKey,
				}),
			),
			Signals: env.Provider,
		}))
		env.Run()
	})

	It("Should publish server sets and deletes", func(ctx SpecContext) {
		sets := env.OpenStreamer(ctx, "sy_opcua_server_set")
		deletes := env.OpenStreamer(ctx, "sy_opcua_server_delete")
		s := server.Server{
			Key:        uuid.New(),
			Rack:       env.Rack.EmbeddedKey,
			Name:       "Boiler PLC " + uuid.New().String(),
			Connection: newConnection("opc.tcp://boiler:4840"),
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[server.Key, *server.Server]().Entry(&s).Exec(ctx, tx)
		})).To(Succeed())
		Expect(svctestutil.ReceiveSetKey(sets)).To(Equal(s.Key))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewDelete[server.Key, *server.Server]().
				Where(gorp.MatchKeys[server.Key, *server.Server](s.Key)).
				Exec(ctx, tx)
		})).To(Succeed())
		Expect(svctestutil.ReceiveDeletedKeys(deletes)).
			To(ContainElement(s.Key))
	})

	It("Should broadcast the create action and each dispatch", func(ctx SpecContext) {
		acts := env.OpenStreamer(ctx, "sy_opcua_server_action_set")
		s := server.Server{
			Rack:       env.Rack.EmbeddedKey,
			Name:       "Boiler PLC " + uuid.New().String(),
			Handle:     "boiler_signals",
			Connection: newConnection("opc.tcp://boiler:4840"),
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		next := func() actions.Scoped[server.Key, server.Action] {
			GinkgoHelper()
			return svctestutil.ReceiveJSON[actions.Scoped[server.Key, server.Action]](
				acts,
			)
		}
		created := next()
		Expect(created.Key).To(Equal(s.Key))
		Expect(created.Actions).To(HaveLen(1))
		Expect(created.Actions[0].Create.Server.Name).To(Equal(s.Name))
		rename := server.NewSetAction(server.SetPayload{
			Path: []string{"name"}, Value: "Mixer PLC " + uuid.New().String(),
		})
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).WithDispatchKey("dk").Apply(ctx, s.Key, rename)
		})).To(Succeed())
		dispatched := next()
		Expect(dispatched.Key).To(Equal(s.Key))
		Expect(dispatched.DispatchKey).To(Equal("dk"))
		Expect(dispatched.Actions).To(HaveLen(1))
		Expect(dispatched.Actions[0].Set.Path).To(Equal([]string{"name"}))
	})
})
