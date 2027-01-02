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
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Cast upgrade", func() {
	const (
		raw       = "func f() f64 {\n    return f64(i64 ms(10hz))\n}"
		rewritten = "func f() f64 {\n    return f64(i64 ms(i64(10hz)))\n}"
		message   = "Kept the number of a cast to another unit"
		rest      = "The cast dropped the unit and kept the number, so 10hz became " +
			"10ms, not 100ms. The update wrote i64 ms(i64(10hz)), which gives the " +
			"same value. To run a flow at a rate x, use time.interval(x)."
	)

	It("Should rewrite Arcs, graphs, and calculations, warn, and compile them", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		stored := storeV062(
			ctx,
			n,
			[]string{"sensor", "scaled"},
			func(cs []channelv1.Channel) {
				cs[1].Expression = "return sensor * f32(i64 ms(10hz))"
			},
		)
		arcs := storeArcs(ctx, n, []string{raw}, []string{"{ x := i64 ms(10hz) }"})
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal(rewritten))
		Expect(sourceOf(ctx, n, arcs[1])).To(Equal("{ x := i64 ms(i64(10hz)) }"))
		Expect(expressionOf(ctx, n, stored[1].Key())).
			To(Equal("return sensor * f32(i64 ms(i64(10hz)))"))
		Expect(statusDescriptions(ctx, n, message)).To(ConsistOf(
			`The text of Arc "text" holds i64 ms(10hz) at line 2, column 16. `+rest,
			`The text of function "f" of Arc "graph" holds i64 ms(10hz) at line 1, `+
				`column 8. `+rest,
			`The text of calculated channel "scaled" holds i64 ms(10hz) at line 1, `+
				`column 21. `+rest,
		))
		Expect(channelv1.StagedTextSites(n.DB)).To(BeEmpty())
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
	})

	It("Should compile an Arc after the rewrite of each kind of series cast", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"sensor"}, func([]channelv1.Channel) {})
		arcs := storeArcs(ctx, n, []string{`func f() i64 {
    rates := [10hz, 20hz]
    raw series i64 := [3, 4]
    a := series i64 ms(rates)
    b := series i64 ms(raw + 1)
    c := series i64(rates)
    d := series f64([1, 2] * 2)
    e := series f64 s([2.5hz])
    g := series i64 ms([1s, 2s])
    h := series f32([])
    j := series i64(raw)
    k := series u64 ms(raw)
    m $= series u64 ms(rates)
    for i, v := series u64(raw) { m[0] = u64 ms(v) }
    return (i64(a[1]) + i64(b[0]) + c[0] + i64(d[0]) + i64(e[0]) + i64(g[0]) +
        len(h) + j[0] + i64(k[1]) + i64(m[0]))
}`}, nil)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).ToNot(ContainSubstring(":= series"))
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
	})

	It("Should compile an Arc after the rewrite of each kind of rate cast", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"sensor"}, func([]channelv1.Channel) {})
		storeModule(ctx, n, "export func rate() i64 hz { return 10hz }\n"+
			"export func period(r i64 hz) i64 ms { return i64 ms(r) }")
		arcs := storeArcs(ctx, n, []string{`import m
import time
rate := 10hz
slow := 0.5hz
func tick() {}
func f() i64 ms {
    rates := [10hz, 20hz]
    a := i64 ms(rate)
    b := i64 ms(slow)
    c := f64 s(2.5khz)
    d := u8 s(rate)
    e := i64 ms(i64 hz(i64 ms(rate)))
    g := i64 ms(rates[1]) + i64 ms(rate * 2)
    h := f"{i64 ms(rate)}"
    k i64 ms := 10 / 2s
    l := i64 ms(10 / 2s) + i64 ms(rate * 2s)
    n := i64 ms(rate) * 2s
    return a + b + e + g + m.period(m.rate()) + i64 ms(m.rate())
}
time.interval(i64 ms(10hz)) -> tick()
time.interval(period=i64 ns(rate)) -> tick()
start := 1
start -> time.wait(duration=i64 ns(10hz)) -> tick()`}, nil)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(statusDescriptions(ctx, n, message)).To(HaveLen(15))
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
	})

	It("Should rewrite an imported file and warn", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		l := MustOpenContext(layer.Open(ctx, n))
		key := importArcText(ctx, n, l, "arc", "cast", raw)
		Expect(sourceOf(ctx, n, key)).To(Equal(rewritten))
		Expect(statusDescriptions(ctx, n, message)).To(ConsistOf(
			`The text of Arc "cast" holds i64 ms(10hz) at line 2, column 16. ` + rest,
		))
		MustSucceed(l.Arc.CompileProgram(ctx, key))
	})

	Describe("The member of a module", func() {
		const (
			module   = "export func rate() i64 hz { return i64 hz(series i64([10])[0]) }"
			importer = "import m\nfunc f() i64 { return i64(i64 ms(m.rate())) }"
			expected = "import m\nfunc f() i64 { return i64(i64 ms(i64(m.rate()))) }"
		)

		It("Should rewrite its cast in a stored Arc", func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			storeV062(ctx, n, []string{"sensor"}, func([]channelv1.Channel) {})
			storeModule(ctx, n, module)
			arcs := storeArcs(ctx, n, []string{importer}, nil)
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal(expected))
			Expect(statusDescriptions(ctx, n, message)).To(HaveLen(1))
			MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
		})

		It("Should rewrite its cast in an imported file", func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			storeV062(ctx, n, []string{"sensor"}, func([]channelv1.Channel) {})
			storeModule(ctx, n, module)
			l := MustOpenContext(layer.Open(ctx, n))
			key := importArcText(ctx, n, l, "arc", "cast", importer)
			Expect(sourceOf(ctx, n, key)).To(Equal(expected))
			MustSucceed(l.Arc.CompileProgram(ctx, key))
		})

		It("Should warn in each Arc that imports a module that does not compile", func(
			ctx SpecContext,
		) {
			n := testutil.NewNode(ctx)
			storeV062(ctx, n, []string{"sensor"}, func([]channelv1.Channel) {})
			storeModule(ctx, n, module+
				"\nfunc bits(xs series i64) series f64 { return series f64(xs) }")
			arcs := storeArcs(ctx, n, []string{importer}, nil)
			l := MustOpenContext(layer.Open(ctx, n))
			key := importArcText(ctx, n, l, "arc", "cast", importer)
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal(importer))
			Expect(sourceOf(ctx, n, key)).To(Equal(importer))
			Expect(statusDescriptions(ctx, n, "Could not check a cast to a time span")).
				To(ConsistOf(
					HavePrefix(
						`The text of Arc "text" holds i64 ms(m.rate()) at line 2`,
					),
					HavePrefix(
						`The text of Arc "cast" holds i64 ms(m.rate()) at line 2`,
					),
				))
		})
	})
})
