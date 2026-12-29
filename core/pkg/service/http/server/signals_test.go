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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/http/auth"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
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

	It("Should publish server sets and deletes", func(ctx SpecContext) {
		sets := env.OpenStreamer(ctx, "sy_http_server_set")
		deletes := env.OpenStreamer(ctx, "sy_http_server_delete")
		s := server.Server{
			Key:  uuid.New(),
			Rack: env.Rack.EmbeddedKey,
			Name: "Boiler PLC",
			Transport: tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
			}}},
			Address: net.Address{Host: "boiler.example.com"},
			Auth:    auth.Auth{Variant: auth.NoneAuth{}},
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
		acts := env.OpenStreamer(ctx, "sy_http_server_action_set")
		var s server.Server
		s.SetDefaults()
		s.Rack = env.Rack.EmbeddedKey
		s.Name = "Weather API"
		s.Address.Host = "weather.example.com"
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
		Expect(created.Actions[0].Create.Server.Name).To(Equal("Weather API"))
		rename := server.NewSetAction(server.SetPayload{
			Path:  []string{"name"},
			Value: "Forecast API",
		})
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.NewWriter(tx).WithDispatchKey("dk").Apply(ctx, s.Key, rename)
			return err
		})).To(Succeed())
		dispatched := next()
		Expect(dispatched.Key).To(Equal(s.Key))
		Expect(dispatched.DispatchKey).To(Equal("dk"))
		Expect(dispatched.Actions).To(HaveLen(1))
		Expect(dispatched.Actions[0].Set.Path).To(Equal([]string{"name"}))
		ch := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		write := server.NewSetAction(server.SetPayload{
			Path: []string{"writes"},
			Value: []server.Write{{
				Key:     "valve",
				Request: server.Request{Method: http.MethodPost, Path: "valve"},
				Channel: ch.Key(),
			}},
		})
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.NewWriter(tx).Apply(ctx, s.Key, write)
			return err
		})).To(Succeed())
		normalized := next()
		Expect(normalized.Actions).To(HaveLen(2))
		Expect(normalized.Actions[1].Set.Path).
			To(Equal([]string{"writes", "valve", "request"}))
	})

	It("Should publish a create when a channel that a server holds is deleted", func(
		ctx SpecContext,
	) {
		svctestutil.ExpectCreateOnChannelDelete(
			ctx,
			env,
			"sy_http_server_action_set",
			func(ch channel.Key) *server.Server {
				var s server.Server
				s.SetDefaults()
				s.Key = uuid.New()
				s.Rack = env.Rack.EmbeddedKey
				s.Name = "Weather API"
				s.Address.Host = "weather.example.com"
				s.Reads = []server.Read{{Channel: ch}}
				return &s
			},
		)
	})
})
