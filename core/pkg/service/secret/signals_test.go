// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package secret_test

import (
	"context"
	"encoding/json/v2"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svctestutil.OpenLayer(ctx, node))
		StartRun(layer.Run)
		Eventually(layer.Signals.Ready()).Should(BeClosed())
	})
	// receive streams the channel with the given name, runs each write and waits for
	// the frame it makes, and returns the samples of the last frame.
	receive := func(ctx context.Context, name string, writes ...func()) [][]byte {
		GinkgoHelper()
		var ch channel.Channel
		Expect(layer.Channel.NewRetrieve().
			Where(channel.MatchNames(name)).
			Entry(&ch).
			Exec(ctx, db)).To(Succeed())
		streamer := MustSucceed(layer.Framer.NewStreamer(ctx, framer.StreamerConfig{
			Keys:        channel.Keys{ch.Key()},
			SendOpenAck: true,
		}))
		requests, responses := confluencetestutil.Attach(streamer, 2)
		sCtx, cancel := signal.WithCancel(ctx)
		shutdown := signal.NewHardShutdown(sCtx, cancel)
		streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
		defer func() {
			requests.Close()
			confluence.Drain(responses)
			Expect(shutdown.Close()).To(Succeed())
		}()
		Eventually(responses.Outlet()).Should(Receive())
		var res framer.StreamerResponse
		for _, write := range writes {
			write()
			Eventually(responses.Outlet(), 5*time.Second).Should(Receive(&res))
		}
		var samples [][]byte
		for sample := range res.Frame.SeriesAt(0).Samples() {
			samples = append(samples, sample)
		}
		return samples
	}
	write := func(ctx context.Context, fn func(secret.Writer) error) {
		GinkgoHelper()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return fn(layer.Secret.NewWriter(tx))
		})).To(Succeed())
	}
	create := func(ctx context.Context, s *secret.Secret) {
		GinkgoHelper()
		write(ctx, func(w secret.Writer) error {
			return w.Create(ctx, s, []byte("hunter2"))
		})
	}
	stored := func(name string) secret.Secret {
		return secret.Secret{
			Variant: secret.StoredSecret{Base: secret.Base{Name: name}},
		}
	}

	It("Should publish each created secret without its value", func(ctx SpecContext) {
		s := stored("Set")
		samples := receive(ctx, "sy_secret_set", func() { create(ctx, &s) })
		Expect(samples).To(HaveLen(1))
		var fields map[string]any
		Expect(json.Unmarshal(samples[0], &fields)).To(Succeed())
		Expect(fields).To(HaveKeyWithValue("key", s.Base().Key.String()))
		Expect(fields).To(HaveKeyWithValue("name", "Set"))
		Expect(fields).NotTo(HaveKey("value"))
	})

	It("Should broadcast a create action without the value", func(ctx SpecContext) {
		s := stored("Action")
		samples := receive(ctx, "sy_secret_action_set", func() { create(ctx, &s) })
		Expect(samples).To(HaveLen(1))
		Expect(string(samples[0])).NotTo(ContainSubstring("value"))
		var scoped actions.Scoped[secret.Key, secret.Action]
		Expect(json.Unmarshal(samples[0], &scoped)).To(Succeed())
		Expect(scoped.Key).To(Equal(s.Base().Key))
		Expect(scoped.Actions).To(HaveLen(1))
		Expect(scoped.Actions[0].Create.Secret.Base().Name).To(Equal("Action"))
	})

	It("Should broadcast a value replace as a change without the value",
		func(ctx SpecContext) {
			s := stored("Replace")
			samples := receive(ctx, "sy_secret_action_set", func() {
				create(ctx, &s)
			}, func() {
				write(ctx, func(w secret.Writer) error {
					_, err := w.Apply(ctx, s.Base().Key, secret.NewReplaceValueAction(
						secret.ReplaceValuePayload{Value: "correct horse"},
					))
					return err
				})
			})
			Expect(samples).To(HaveLen(1))
			Expect(string(samples[0])).NotTo(ContainSubstring("correct horse"))
			var scoped actions.Scoped[secret.Key, secret.Action]
			Expect(json.Unmarshal(samples[0], &scoped)).To(Succeed())
			Expect(scoped.Actions).To(HaveLen(1))
			Expect(scoped.Actions[0].Type).To(Equal(secret.ActionTypeValueChanged))
			Expect(scoped.Actions[0].ReplaceValue).To(BeNil())
			Expect(scoped.Actions[0].ValueChanged.Updated).To(BeNumerically(">", 0))
		})

	It("Should publish the key of each deleted secret", func(ctx SpecContext) {
		s := stored("Delete")
		create(ctx, &s)
		samples := receive(ctx, "sy_secret_delete", func() {
			write(ctx, func(w secret.Writer) error {
				return w.Delete(ctx, s.Base().Key)
			})
		})
		Expect(samples).To(HaveLen(1))
		Expect(uuid.UUID(samples[0])).To(Equal(s.Base().Key))
	})
})
