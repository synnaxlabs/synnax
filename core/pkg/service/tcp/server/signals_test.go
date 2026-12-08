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
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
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
		type scopedFrame struct {
			Key         uuid.UUID `json:"key"`
			DispatchKey string    `json:"dispatch_key"`
			Actions     []struct {
				Type string `json:"type"`
			} `json:"actions"`
		}
		receive := func() scopedFrame {
			GinkgoHelper()
			return svctestutil.ReceiveJSON[scopedFrame](acts)
		}
		created := receive()
		Expect(created.Key).To(Equal(d.Key))
		Expect(created.Actions).To(HaveLen(1))
		Expect(created.Actions[0].Type).To(Equal("create"))
		apply := func(name string) error {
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
		}
		Expect(apply("")).To(MatchError(ContainSubstring("name")))
		Consistently(acts.Outlet(), 500*time.Millisecond).ShouldNot(Receive())
		Expect(apply("Renamed")).To(Succeed())
		applied := receive()
		Expect(applied.Key).To(Equal(d.Key))
		Expect(applied.DispatchKey).To(Equal("dk-1"))
	})

	It("Should publish a group clear with no dispatch key on a rack move", func(
		ctx SpecContext,
	) {
		d := newServer()
		g := group.Group{
			Key:    uuid.New(),
			Name:   "Pumps",
			Parent: new(d.Rack.ResourceID()),
			Scope:  resource.TypeDevice,
		}
		other := rack.Rack{Name: "Other"}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := gorp.NewCreate[group.Key, group.Group]().
				Entry(&g).
				Exec(ctx, tx); err != nil {
				return err
			}
			if err := env.Rack.NewWriter(tx).Create(ctx, &other); err != nil {
				return err
			}
			d.Group = &g.Key
			return svc.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, d.Key)
			})).To(Succeed())
		})
		acts := env.OpenStreamer(ctx, "sy_tcp_server_action_set")
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).WithDispatchKey("dk-2").Apply(
				ctx,
				d.Key,
				server.NewSetAction(server.SetPayload{
					Path:  []string{"rack"},
					Value: other.Key,
				}),
			)
		})).To(Succeed())
		type scopedFrame struct {
			Key         uuid.UUID `json:"key"`
			DispatchKey string    `json:"dispatch_key"`
			Actions     []struct {
				Type string `json:"type"`
				Set  *struct {
					Path []string `json:"path"`
				} `json:"set"`
			} `json:"actions"`
		}
		var frames []scopedFrame
		Eventually(func(g Gomega) {
			var res framer.StreamerResponse
			g.Expect(acts.Outlet()).To(Receive(&res))
			for sample := range res.Frame.SeriesAt(0).Samples() {
				var f scopedFrame
				g.Expect(json.Unmarshal(sample, &f)).To(Succeed())
				frames = append(frames, f)
			}
			g.Expect(len(frames)).To(BeNumerically(">=", 2))
		}, 5*time.Second).Should(Succeed())
		Expect(frames).To(ContainElement(SatisfyAll(
			HaveField("Key", d.Key),
			HaveField("DispatchKey", ""),
			HaveField("Actions", ContainElement(
				HaveField("Set.Path", Equal([]string{"group"})),
			)),
		)))
		Expect(frames).To(ContainElement(HaveField("DispatchKey", "dk-2")))
	})
})
