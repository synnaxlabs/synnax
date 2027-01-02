// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Unit upgrade", func() {
	const (
		module = "export limit := 3.0psi\n" +
			"export func gap(v f64 V, i f64 A) f64 m { return f64 m(v * i) }"
		raw = "import m\n" +
			"func f() f64 { return m.gap(7V, 2A) * 2s + m.limit * 2s }"
		rewritten = "import m\n" +
			"func f() f64 { return f64(m.gap(7V, 2A) * 2s) + f64(m.limit * 2s) }"
	)

	It("Should write a cast in Arcs, modules, graphs, and calculations, once", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		stored := storeV062(
			ctx,
			n,
			[]string{"sensor", "scaled", "either"},
			func(cs []channelv1.Channel) {
				cs[1].Expression = "return sensor * (10 / 4s)"
				cs[2].Expression = "if sensor > 9 { return f32 psi(sensor) }\n" +
					"return 10 / 4s"
			},
		)
		m := storeModule(ctx, n, module)
		plain := "func f() i64 { return 3 * 2 / 4 }"
		arcs := storeArcs(ctx, n, []string{raw, plain}, []string{"{ x := 10 / 2s }"})
		upgrade := func() {
			GinkgoHelper()
			l := MustSucceed(layer.Open(ctx, n))
			defer func() { Expect(l.Close(ctx)).To(Succeed()) }()
			Expect(sourceOf(ctx, n, m)).To(Equal(
				"export limit := 3.0psi\n" +
					"export func gap(v f64 V, i f64 A) f64 m { return f64 m(f64(v * i)) }",
			))
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal(rewritten))
			Expect(sourceOf(ctx, n, arcs[1])).To(Equal(plain))
			Expect(sourceOf(ctx, n, arcs[2])).To(Equal("{ x := i64(10 / 2s) }"))
			Expect(expressionOf(ctx, n, stored[1].Key())).
				To(Equal("return sensor * (f32(10 / 4s))"))
			MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
			either := calculationOf(ctx, n, l.Calculation, stored[2].Key())
			Expect(either.Expression).To(Equal(
				"if sensor > 9 { return f32 psi(sensor) }\nreturn f32 psi(f32(10 / 4s))",
			))
			var ch channel.Channel
			Expect(l.Channel.NewRetrieve().
				Where(channel.MatchKeys(stored[2].Key())).
				Entry(&ch).
				Exec(ctx, n.DB)).To(Succeed())
			MustSucceed(compiler.Compile(ctx, n.DB, compiler.Config{
				ChannelService: l.Channel, Channel: ch, Calculation: either,
			}))
		}
		upgrade()
		upgrade()
	})

	It("Should write a cast in an imported file", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"sensor"}, func([]channelv1.Channel) {})
		storeModule(ctx, n, module)
		l := MustOpenContext(layer.Open(ctx, n))
		key := importArcText(ctx, n, l, "arc", "units", raw)
		Expect(sourceOf(ctx, n, key)).To(Equal(rewritten))
		MustSucceed(l.Arc.CompileProgram(ctx, key))
	})
})
