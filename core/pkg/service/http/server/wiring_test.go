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
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Wiring", func() {
	speed := uuid.MustParse("0198a1b2-0000-4000-8000-000000000001")
	unit := http.QueryParam{Parameter: "unit", Value: "°C"}
	site := http.QueryParam{Parameter: "site", Value: "a&b"}

	Describe("ReadPlace", func() {
		It("Should name the value and the whole request", func() {
			Expect(server.ReadPlace(
				http.MethodGet, "/fridge", []http.QueryParam{unit, site}, "/temp",
			)).To(Equal(`"/temp" in GET /fridge?site=a%26b&unit=%C2%B0C`))
		})

		It("Should give two spellings of a request one name", func() {
			Expect(server.ReadPlace(
				http.MethodGet, "fridge", []http.QueryParam{unit, site}, "/temp",
			)).To(Equal(server.ReadPlace(
				http.MethodGet, "//fridge", []http.QueryParam{site, unit}, "/temp",
			)))
		})
	})

	Describe("WritePlace", func() {
		It("Should name the field and the whole request", func() {
			Expect(server.WritePlace(
				http.MethodPost, "setpoint", []http.QueryParam{unit}, speed,
			)).To(Equal(
				"field " + speed.String() + " of POST /setpoint?unit=%C2%B0C",
			))
		})
	})

	Describe("Places", Ordered, func() {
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
				Secret: secrets,
				Certificate: MustOpen(
					certificate.OpenService(ctx, certificate.ServiceConfig{
						DB:      env.Node.DB,
						Secret:  secrets,
						Status:  env.Status,
						Rack:    env.Rack.EmbeddedKey,
						HostKey: env.Node.Identity.HostKey,
					}),
				),
			}))
		})

		It("Should return the channel of each value and field", func(
			ctx SpecContext,
		) {
			chs := make([]channel.Channel, 3)
			for i := range chs {
				chs[i] = channel.Channel{
					Name:     channeltestutil.UniqueChannelName(),
					DataType: telem.Float64T,
					Virtual:  true,
				}
			}
			var s server.Server
			s.SetDefaults()
			s.Rack, s.Name = env.Rack.EmbeddedKey, "Fridge API"
			s.Address.Host = "fridge.example.com"
			Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := env.Channel.NewWriter(tx).CreateMany(ctx, &chs); err != nil {
					return err
				}
				request := server.Request{Method: http.MethodPost, Path: "setpoint"}
				s.Reads = []server.Read{{
					Key: "temp",
					Request: server.ReadRequest{
						Method: http.MethodGet, Path: "fridge",
					},
					Pointer: "/temp",
					Channel: chs[0].Key(),
				}}
				s.Writes = []server.Write{
					{Key: "whole", Request: request, Channel: chs[1].Key()},
					{
						Key:     "speed",
						Request: request,
						Field:   &speed,
						Channel: chs[2].Key(),
					},
				}
				return svc.NewWriter(tx).Create(ctx, &s)
			})).To(Succeed())
			Expect(svc.Places(ctx, env.Node.DB, s.Key)).To(Equal(wiring.Places{
				`"/temp" in GET /fridge`: []channel.Key{chs[0].Key()},
				"field " + speed.String() + " of POST /setpoint": []channel.Key{
					chs[2].Key(),
				},
			}))
		})

		It("Should return an error for a server that does not exist", func(
			ctx SpecContext,
		) {
			Expect(svc.Places(ctx, env.Node.DB, uuid.New())).Error().
				To(MatchError(query.ErrNotFound))
		})
	})
})
