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
	"encoding/json/v2"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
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
			Signals: env.Provider,
		}))
		env.Run()
	})

	It("Should make the server a use of each channel it binds, by direction", func(
		ctx SpecContext,
	) {
		idx := channel.Channel{
			Name:     channeltestutil.UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Channel.NewWriter(tx).Create(ctx, &idx)
		})).To(Succeed())
		chs := []channel.Channel{
			{
				Name:       channeltestutil.UniqueChannelName(),
				DataType:   telem.Float64T,
				LocalIndex: idx.LocalKey,
			},
			{
				Name:     channeltestutil.UniqueChannelName(),
				DataType: telem.Float64T,
				Virtual:  true,
			},
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Channel.NewWriter(tx).CreateMany(ctx, &chs)
		})).To(Succeed())
		s := server.Server{
			Key:        uuid.New(),
			Rack:       env.Rack.EmbeddedKey,
			Name:       "Boiler PLC",
			Connection: newConnection("opc.tcp://boiler:4840"),
			Reads: []server.Read{
				{Node: "ns=2;s=Temp", Index: idx.Key(), Channel: chs[0].Key()},
			},
			Writes: []server.Write{{Node: "ns=2;s=Valve", Channel: chs[1].Key()}},
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[server.Key, server.Server]().Entry(&s).Exec(ctx, tx)
		})).To(Succeed())
		holder := gorp.Target{Table: "opcua_server", Key: gorp.FormatKey(s.Key)}
		uses := MustSucceed(env.Channel.Uses(
			ctx,
			env.Node.DB,
			[]channel.Key{idx.Key(), chs[0].Key(), chs[1].Key()},
		))
		Expect(uses[0]).To(ContainElement(
			channel.Use{Holder: holder, Direction: channel.DirectionWrite},
		))
		Expect(uses[1]).To(ContainElement(
			channel.Use{Holder: holder, Direction: channel.DirectionWrite},
		))
		Expect(uses[2]).To(ContainElement(
			channel.Use{Holder: holder, Direction: channel.DirectionRead},
		))
	})

	It("Should publish server sets and deletes", func(ctx SpecContext) {
		sets := env.OpenStreamer(ctx, "sy_opcua_server_set")
		deletes := env.OpenStreamer(ctx, "sy_opcua_server_delete")
		s := server.Server{
			Key:        uuid.New(),
			Rack:       env.Rack.EmbeddedKey,
			Name:       "Boiler PLC",
			Connection: newConnection("opc.tcp://boiler:4840"),
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[server.Key, server.Server]().Entry(&s).Exec(ctx, tx)
		})).To(Succeed())
		var res framer.StreamerResponse
		Eventually(sets.Outlet(), 5*time.Second).Should(Receive(&res))
		var written struct {
			Key uuid.UUID `json:"key"`
		}
		for sample := range res.Frame.SeriesAt(0).Samples() {
			Expect(json.Unmarshal(sample, &written)).To(Succeed())
		}
		Expect(written.Key).To(Equal(s.Key))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewDelete[server.Key, server.Server]().
				Where(gorp.MatchKeys[server.Key, server.Server](s.Key)).
				Exec(ctx, tx)
		})).To(Succeed())
		Eventually(deletes.Outlet(), 5*time.Second).Should(Receive(&res))
		var removed []uuid.UUID
		for sample := range res.Frame.SeriesAt(0).Samples() {
			removed = append(removed, uuid.UUID(sample))
		}
		Expect(removed).To(ContainElement(s.Key))
	})

	It("Should broadcast the create action and each dispatch", func(ctx SpecContext) {
		acts := env.OpenStreamer(ctx, "sy_opcua_server_action_set")
		s := server.Server{
			Rack:       env.Rack.EmbeddedKey,
			Name:       "Boiler PLC",
			Connection: newConnection("opc.tcp://boiler:4840"),
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &s)
		})).To(Succeed())
		next := func() actions.Scoped[server.Key, server.Action] {
			GinkgoHelper()
			var res framer.StreamerResponse
			Eventually(acts.Outlet(), 5*time.Second).Should(Receive(&res))
			var scoped actions.Scoped[server.Key, server.Action]
			for sample := range res.Frame.SeriesAt(0).Samples() {
				Expect(json.Unmarshal(sample, &scoped)).To(Succeed())
			}
			return scoped
		}
		created := next()
		Expect(created.Key).To(Equal(s.Key))
		Expect(created.Actions).To(HaveLen(1))
		Expect(created.Actions[0].Create.Server.Name).To(Equal("Boiler PLC"))
		cmd := MustSucceed(
			channeltestutil.CreateVirtual(ctx, env.Node.DB, env.Channel, 1),
		)[0]
		writes := server.NewSetAction(server.SetPayload{
			Path: []string{"writes"},
			Value: []map[string]any{
				{"key": cmd.String(), "node": "NSU=urn:plc;s=Valve", "channel": cmd},
			},
		})
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := svc.NewWriter(tx).WithDispatchKey("dk").Apply(ctx, s.Key, writes)
			return err
		})).To(Succeed())
		dispatched := next()
		Expect(dispatched.Key).To(Equal(s.Key))
		Expect(dispatched.DispatchKey).To(Equal("dk"))
		Expect(dispatched.Actions).To(HaveLen(2))
		Expect(dispatched.Actions[1].Set.Path).To(Equal([]string{"writes"}))
	})
})
