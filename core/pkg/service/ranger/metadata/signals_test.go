// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metadata_test

import (
	"encoding/json/v2"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", func() {
	It("Should publish a create for each pair and an applied batch", func(
		ctx SpecContext,
	) {
		type batch = actions.Scoped[string, metadata.Action]
		env := svctestutil.OpenSignals(ctx)
		ranges := MustOpen(ranger.OpenService(ctx, ranger.ServiceConfig{
			DB:    env.Node.DB,
			Group: env.Group,
		}))
		pairs := MustOpen(metadata.OpenService(ctx, metadata.ServiceConfig{
			DB:      env.Node.DB,
			Signals: env.Provider,
		}))
		r := ranger.Range{Name: "Range", TimeRange: telem.NewRangeSeconds(5, 10)}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return ranges.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		env.Run()
		acts := env.OpenStreamer(ctx, "sy_range_metadata_action_set")
		a := metadata.Pair{Range: r.Key, Key: "a", Value: "1"}
		b := metadata.Pair{Range: r.Key, Key: "b", Value: "2"}
		write := func(fn func(metadata.Writer) error) {
			GinkgoHelper()
			Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return fn(pairs.NewWriter(tx).WithDispatchKey("dk"))
			})).To(Succeed())
		}
		write(func(w metadata.Writer) error { return w.Create(ctx, a, b) })
		write(func(w metadata.Writer) error {
			return w.Apply(ctx, a.GorpKey(), metadata.NewSetAction(
				metadata.SetPayload{Path: []string{"value"}, Value: "after"},
			))
		})
		created := func(p metadata.Pair) OmegaMatcher {
			return SatisfyAll(
				HaveField("Key", p.GorpKey()),
				HaveField("DispatchKey", "dk"),
				HaveField("Actions", Equal([]metadata.Action{
					metadata.NewCreateAction(metadata.CreatePayload{Pair: p}),
				})),
			)
		}
		var batches []batch
		Eventually(func(g Gomega) {
			var res framer.StreamerResponse
			g.Expect(acts.Outlet()).To(Receive(&res))
			for sample := range SeriesAt(res.Frame, 0).Samples() {
				var next batch
				g.Expect(json.Unmarshal(sample, &next)).To(Succeed())
				batches = append(batches, next)
			}
			g.Expect(batches).To(HaveExactElements(
				created(a),
				created(b),
				SatisfyAll(
					HaveField("Key", a.GorpKey()),
					HaveField("DispatchKey", "dk"),
					HaveField("Actions", HaveExactElements(SatisfyAll(
						HaveField("Set.Path", Equal([]string{"value"})),
						HaveField("Set.Value", "after"),
					))),
				),
			))
		}, 5*time.Second).Should(Succeed())
	})

	It("Should fail to open when another built-in holds the action channel", func(
		ctx SpecContext,
	) {
		env := svctestutil.OpenSignals(ctx)
		MustOpen(ranger.OpenService(ctx, ranger.ServiceConfig{
			DB:    env.Node.DB,
			Group: env.Group,
		}))
		ch := channel.Channel{
			Name:     "sy_range_metadata_action_set",
			DataType: telem.Uint8T,
			Virtual:  true,
			RawKey:   channel.FreeKey,
		}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Channel.NewWriter(tx).Declare(ctx, &ch)
		})).To(Succeed())
		Expect(metadata.OpenService(ctx, metadata.ServiceConfig{
			DB:      env.Node.DB,
			Signals: env.Provider,
		})).Error().To(MatchError(ContainSubstring("another data type")))
	})
})
