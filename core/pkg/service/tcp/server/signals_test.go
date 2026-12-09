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
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/tcp/server"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/net"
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
		svc = MustOpen(server.OpenService(ctx, server.ServiceConfig{
			DB:      env.Node.DB,
			Status:  env.Status,
			Signals: env.Provider,
		}))
		env.Run()
	})

	newServer := func() server.Server {
		return server.Server{
			Rack:    env.Rack.EmbeddedKey,
			Name:    "PLC",
			Address: net.Endpoint{Host: "10.0.0.5", Port: 502},
		}
	}

	It("Should publish server sets and deletes", func(ctx SpecContext) {
		sets := env.OpenStreamer(ctx, "sy_tcp_server_set")
		deletes := env.OpenStreamer(ctx, "sy_tcp_server_delete")
		d := newServer()
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		Expect(svctestutil.ReceiveSetKey(sets)).To(Equal(d.Key))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, d.Key)
		})).To(Succeed())
		Expect(svctestutil.ReceiveDeletedKeys(deletes)).
			To(ContainElement(d.Key))
	})

	It("Should publish create and dispatched actions with their dispatch key", func(
		ctx SpecContext,
	) {
		d := newServer()
		acts := env.OpenStreamer(ctx, "sy_tcp_server_action_set")
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, d.Key)
			})).To(Succeed())
		})
		svctestutil.ExpectDispatchedActions(acts, d.Key, func(name string) error {
			return env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).WithDispatchKey("dk-1").Apply(
					ctx,
					d.Key,
					server.NewSetAction(server.SetPayload{
						Path:  []string{"name"},
						Value: name,
					}),
				)
			})
		})
	})
})
