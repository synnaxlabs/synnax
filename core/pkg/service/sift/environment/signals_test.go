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
	"encoding/json/v2"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		env     *svctestutil.Signals
		secrets *secret.Service
		svc     *environment.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		svc, secrets, _ = openService(
			ctx,
			env.Node.DB,
			env.Status,
			env.Rack,
			env.Provider,
		)
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Rack.NewWriter(tx).Apply(
				ctx,
				env.Rack.EmbeddedKey,
				rack.NewSetAction(rack.SetPayload{
					Path:  []string{"integrations"},
					Value: []string{environment.Integration},
				}),
			)
		})).To(Succeed())
		env.Run()
	})

	It("Should publish environment sets and deletes", func(ctx SpecContext) {
		sets := env.OpenStreamer(ctx, "sy_sift_environment_set")
		deletes := env.OpenStreamer(ctx, "sy_sift_environment_delete")
		apiKey := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "Sift API key"},
		}}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return secrets.NewWriter(tx).Create(ctx, &apiKey, []byte("key"))
		})).To(Succeed())
		s := environment.Environment{
			Key:       uuid.New(),
			Rack:      env.Rack.EmbeddedKey,
			Name:      "Boiler Environment",
			Transport: environment.Transport{Variant: environment.PlaintextTransport{}},
			Address:   net.Address{Host: "boiler.example.com"},
			APIKey:    apiKey.Base().Key,
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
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
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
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
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return secrets.NewWriter(tx).Create(ctx, &apiKey, []byte("key"))
		})).To(Succeed())
		e := environment.Environment{
			Rack:      env.Rack.EmbeddedKey,
			Name:      "Pump Environment",
			Transport: environment.Transport{Variant: environment.PlaintextTransport{}},
			Address:   net.Address{Host: "pump.example.com"},
			APIKey:    apiKey.Base().Key,
		}
		acts := env.OpenStreamer(ctx, "sy_sift_environment_action_set")
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &e)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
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
			return env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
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
