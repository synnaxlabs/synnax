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
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Lone value upgrade", func() {
	It("Should put a value with no effect in a comment, and compile", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		arcs := storeArcs(ctx, n, []string{"func f(x f64) {\n    x * 2\n}"}, nil)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).
			To(Equal("func f(x f64) {\n    /* x * 2 */\n}"))
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
	})

	It("Should put a value that reads a channel in a variable, compile, and warn", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"raw"}, func([]channelv1.Channel) {})
		const text = "func f() {\n    raw * 2\n}"
		arcs := storeArcs(ctx, n, []string{text}, nil)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).
			To(Equal("func f() {\n    unused := raw * 2\n}"))
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
		var warnings []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().
			Where(status.MatchVariants[any](status.VariantWarning)).
			Entries(&warnings).Exec(ctx, n.DB)).To(Succeed())
		Expect(warnings).To(ContainElement(And(
			HaveField("Message", "Changed a line that is only a value"),
			HaveField("Description", And(
				ContainSubstring("so the text does the same"),
				ContainSubstring("line 2, column 5"),
			)),
		)))
	})

	It("Should let a value of a stage flow to a function, and compile", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"raw"}, func([]channelv1.Channel) {})
		const text = "func one() f64 {\n    return 1.0\n}\n" +
			"s := stage {\n    one() + 1.0\n    one() > f64(raw)\n    raw * 2\n}\n"
		arcs := storeArcs(ctx, n, []string{text}, nil)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal(
			"func one() f64 {\n    return 1.0\n}\n" +
				"s := stage {\n    one() + 1.0 -> unused_value()\n" +
				"    one() > f64(raw) -> unused_value_2()\n    /* raw * 2 */\n}\n" +
				"\nfunc unused_value() {v f64} {}\n" +
				"\nfunc unused_value_2() {v bool} {}\n",
		))
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
	})

	It("Should keep the items of a stage apart after it removes their commas", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"raw"}, func([]channelv1.Channel) {})
		const one = "func one() f64 {\n    return 1.0\n}\n"
		key := storeArcV062(ctx, n, one+"s := stage {\n    one(), -raw\n}\n")
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, key)).
			To(Equal(one + "s := stage {\n    one()\n    /* -raw */\n}\n"))
		MustSucceed(l.Arc.CompileProgram(ctx, key))
	})

	It(
		"Should rewrite a value of a stage that calls a stored module, and compile",
		func(
			ctx SpecContext,
		) {
			n := testutil.NewNode(ctx)
			module := storeModule(ctx, n,
				"export func count() f64 {\n    1 + 2\n    return 1.0\n}")
			arcs := storeArcs(ctx, n, []string{
				"import m\ns := stage {\n    m.count() + 1.0\n}\n",
			}, nil)
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, module)).
				To(Equal("export func count() f64 {\n    /* 1 + 2 */\n    return 1.0\n}"))
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal(
				"import m\ns := stage {\n    m.count() + 1.0 -> unused_value()\n}\n" +
					"\nfunc unused_value() {v f64} {}\n",
			))
			MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
		},
	)

	It("Should rewrite the lone values and the casts of a program and its module, and "+
		"compile", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"raw"}, func([]channelv1.Channel) {})
		module := storeModule(ctx, n,
			"export func wait() i64 ms {\n    1 + 2\n    return i64 ms(10hz)\n}")
		arcs := storeArcs(ctx, n, []string{
			"import m\nfunc f() {\n    raw * 2\n    x := i64 ms(5hz)\n}\n" +
				"s := stage {\n    m.wait() + 1ms\n}\n",
		}, nil)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, module)).To(Equal(
			"export func wait() i64 ms {\n    /* 1 + 2 */\n" +
				"    return i64 ms(i64(10hz))\n}",
		))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal(
			"import m\nfunc f() {\n    unused := raw * 2\n" +
				"    x := i64 ms(i64(5hz))\n}\n" +
				"s := stage {\n    m.wait() + 1ms -> unused_value()\n}\n" +
				"\nfunc unused_value() {v i64 ms} {}\n",
		))
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
	})

	It("Should warn about a line and about the cast at its start", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"raw"}, func([]channelv1.Channel) {})
		arcs := storeArcs(
			ctx, n, []string{"s := stage {\n    i64 ms(10hz)\n}\n"}, nil,
		)
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal(
			"s := stage {\n    i64 ms(i64(10hz)) -> unused_value()\n}\n" +
				"\nfunc unused_value() {v i64 ms} {}\n",
		))
		Expect(statusDescriptions(ctx, n, "Changed a line that is only a value")).
			To(ConsistOf(ContainSubstring("at line 2, column 5")))
		Expect(statusDescriptions(
			ctx, n, "Kept the number of a cast to another unit",
		)).To(ConsistOf(ContainSubstring("i64 ms(10hz) at line 2, column 5")))
		Expect(channelv1.StagedTextSites(n.DB)).To(BeEmpty())
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
	})

	It("Should give a value of a stage whose unit the casts take off a function that "+
		"takes it, and compile", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		const volts = "func volts() f64 V {\n    return 2.0V\n}\n"
		key := storeArcV062(ctx, n, volts+
			"s := stage {\n    volts() * 2.0A\n    volts() *\n        3.0A\n}\n"+
			"func f(v f64 V) f64 {\n    return v *\n        2.0A\n}\n")
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, key)).To(Equal(
			volts + "s := stage {\n    f64(volts() * 2.0A) -> unused_value()\n" +
				"    (f64(volts() *\n        3.0A)) -> unused_value()\n}\n" +
				"func f(v f64 V) f64 {\n    return (f64(v *\n        2.0A))\n}\n" +
				"\nfunc unused_value() {v f64} {}\n",
		))
		MustSucceed(l.Arc.CompileProgram(ctx, key))
	})
})
