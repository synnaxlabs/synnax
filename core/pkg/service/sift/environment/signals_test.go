// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package environment_test

import (
	"context"
	"encoding/json/v2"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/signal"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		node       testutil.Node
		channelSvc *channel.Service
		framerSvc  *framer.Service
		rackSvc    *rack.Service
		secrets    *secret.Service
		svc        *environment.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node = testutil.NewNode(ctx)
		groups := MustOpen(group.OpenService(
			ctx,
			group.ServiceConfig{DB: node.DB, NameRules: channeltestutil.NameRules()},
		))
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: node.DB}))
		stat := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: node.DB}))
		rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:      node.DB,
			HostKey: node.Identity.HostKey,
			Status:  stat,
			DriverRole: MustSucceed(
				racktestutil.CreateDriverRole(ctx, node.DB, roleSvc),
			),
		}))
		channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      node.DB,
			HostKey: node.Identity.HostKey,
			Status:  stat,
			Group:   groups,
		}))
		calcSvc := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:      node.DB,
			Channel: channelSvc,
		}))
		graph := MustOpen(calcgraph.Open(ctx, calcgraph.Config{
			DB:          node.DB,
			Calculation: calcSvc,
			Channel:     channelSvc,
			Status:      stat,
			Group:       groups,
		}))
		framerSvc = MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
			DB:           node.DB,
			Framer:       node.Framer,
			Channel:      channelSvc,
			Calculation:  calcSvc,
			ChannelGraph: graph,
		}))
		sigs := MustSucceed(signals.New(signals.Config{
			DB:      node.DB,
			Channel: channelSvc,
			Framer:  node.Framer,
		}))
		svc, secrets, _ = openService(ctx, node.DB, stat, rackSvc, sigs)
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return rackSvc.NewWriter(tx).Apply(
				ctx,
				rackSvc.EmbeddedKey,
				rack.NewSetAction(rack.SetPayload{
					Path:  []string{"integrations"},
					Value: []string{environment.Integration},
				}),
			)
		})).To(Succeed())
		StartRun(sigs.Run)
		Eventually(sigs.Ready()).Should(BeClosed())
	})

	openStreamer := func(
		ctx context.Context,
		name string,
	) confluence.Outlet[framer.StreamerResponse] {
		GinkgoHelper()
		var ch channel.Channel
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchNames(name)).
			Entry(&ch).
			Exec(ctx, node.DB)).To(Succeed())
		streamer := MustSucceed(framerSvc.NewStreamer(ctx, framer.StreamerConfig{
			Keys:        channel.Keys{ch.Key()},
			SendOpenAck: true,
		}))
		requests, responses := confluencetestutil.Attach(streamer, 2)
		sCtx, cancel := signal.WithCancel(ctx)
		shutdown := signal.NewHardShutdown(sCtx, cancel)
		streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		DeferCleanup(func() {
			requests.Close()
			confluence.Drain(responses)
			Expect(shutdown.Close()).To(Succeed())
		})
		Eventually(responses.Outlet(), 5*time.Second).Should(Receive())
		return responses
	}

	It("Should publish environment sets and deletes", func(ctx SpecContext) {
		sets := openStreamer(ctx, "sy_sift_environment_set")
		deletes := openStreamer(ctx, "sy_sift_environment_delete")
		apiKey := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "Sift API key"},
		}}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return secrets.NewWriter(tx).Create(ctx, &apiKey, []byte("key"))
		})).To(Succeed())
		s := environment.Environment{
			Key:       uuid.New(),
			Rack:      rackSvc.EmbeddedKey,
			Name:      "Boiler Environment",
			Transport: environment.Transport{Variant: environment.PlaintextTransport{}},
			Address:   net.Address{Host: "boiler.example.com"},
			APIKey:    apiKey.Base().Key,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewCreate[environment.Key, environment.Environment]().Entry(&s).
				Exec(ctx, tx)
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
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.NewDelete[environment.Key, environment.Environment]().
				Where(gorp.MatchKeys[environment.Key, environment.Environment](s.Key)).
				Exec(ctx, tx)
		})).To(Succeed())
		Eventually(deletes.Outlet(), 5*time.Second).Should(Receive(&res))
		var removed []uuid.UUID
		for sample := range res.Frame.SeriesAt(0).Samples() {
			removed = append(removed, uuid.UUID(sample))
		}
		Expect(removed).To(ContainElement(s.Key))
	})

	It("Should publish create and dispatched actions with their dispatch key", func(
		ctx SpecContext,
	) {
		apiKey := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "Sift API key"},
		}}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return secrets.NewWriter(tx).Create(ctx, &apiKey, []byte("key"))
		})).To(Succeed())
		e := environment.Environment{
			Rack:      rackSvc.EmbeddedKey,
			Name:      "Pump Environment",
			Transport: environment.Transport{Variant: environment.PlaintextTransport{}},
			Address:   net.Address{Host: "pump.example.com"},
			APIKey:    apiKey.Base().Key,
		}
		acts := openStreamer(ctx, "sy_sift_environment_action_set")
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &e)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, e.Key)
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
			var res framer.StreamerResponse
			Eventually(acts.Outlet(), 5*time.Second).Should(Receive(&res))
			var scoped scopedFrame
			for sample := range res.Frame.SeriesAt(0).Samples() {
				Expect(json.Unmarshal(sample, &scoped)).To(Succeed())
			}
			return scoped
		}
		created := receive()
		Expect(created.Key).To(Equal(e.Key))
		Expect(created.Actions).To(HaveLen(1))
		Expect(created.Actions[0].Type).To(Equal("create"))
		apply := func(name string) error {
			return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).WithDispatchKey("dk-1").Apply(
					ctx,
					e.Key,
					environment.NewSetAction(environment.SetPayload{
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
		Expect(applied.Key).To(Equal(e.Key))
		Expect(applied.DispatchKey).To(Equal("dk-1"))
	})
})
