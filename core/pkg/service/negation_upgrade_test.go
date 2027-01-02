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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Unsigned negation upgrade", func() {
	const (
		text      = "func f() i64 { return i64(-raw) }"
		rewritten = "func f() i64 { return i64((0 - raw)) }"
	)
	// store stores a u8 channel "raw" and a calculation of it.
	store := func(ctx context.Context, n testutil.Node) []channelv1.Channel {
		GinkgoHelper()
		return storeV062(
			ctx,
			n,
			[]string{"raw", "negated"},
			func(cs []channelv1.Channel) {
				cs[0].DataType = telem.Uint8T
				cs[1].DataType = telem.Uint8T
				cs[1].Expression = "return -raw"
			},
		)
	}

	It("Should rewrite Arcs, graphs, and calculations, and compile them", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		stored := store(ctx, n)
		arcs := storeArcs(ctx, n, []string{text}, []string{"{ return -raw }"})
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, arcs[0])).To(Equal(rewritten))
		Expect(sourceOf(ctx, n, arcs[1])).To(Equal("{ return (0 - raw) }"))
		Expect(expressionOf(ctx, n, stored[1].Key())).To(Equal("return (0 - raw)"))
		MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
	})

	Describe("The member of a module", func() {
		const (
			module   = "export func count(x u8) u8 { return -x }"
			importer = "import m\nfunc f() i64 { return i64(-m.count(1)) }"
			expected = "import m\nfunc f() i64 { return i64((0 - m.count(1))) }"
		)

		It("Should rewrite its negation in a stored Arc", func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			store(ctx, n)
			stored := storeModule(ctx, n, module)
			arcs := storeArcs(ctx, n, []string{importer}, nil)
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, stored)).
				To(Equal("export func count(x u8) u8 { return (0 - x) }"))
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal(expected))
			MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
		})

		It("Should rewrite its negation in an imported file", func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			store(ctx, n)
			storeModule(ctx, n, module)
			l := MustOpenContext(layer.Open(ctx, n))
			key := importArcText(ctx, n, l, "arc", "negation", importer)
			Expect(sourceOf(ctx, n, key)).To(Equal(expected))
			MustSucceed(l.Arc.CompileProgram(ctx, key))
		})
	})

	Describe("An Arc and a module that also need a cast", func() {
		const (
			module = "export func rate(x u32 hz) u32 hz {\n" +
				"    y := u32 ms(x)\n    return -x\n}"
			importer = "import m\nfunc f(r u32 hz) i64 { " +
				"return i64(i64 ms(-m.rate(r))) }"
			expected = "import m\nfunc f(r u32 hz) i64 { " +
				"return i64(i64 ms(i64((0 - m.rate(r))))) }"
		)

		It("Should rewrite both in a stored Arc", func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			store(ctx, n)
			stored := storeModule(ctx, n, module)
			arcs := storeArcs(ctx, n, []string{importer}, nil)
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, stored)).To(Equal(
				"export func rate(x u32 hz) u32 hz {\n" +
					"    y := u32 ms(u32(x))\n    return (0 - x)\n}",
			))
			Expect(sourceOf(ctx, n, arcs[0])).To(Equal(expected))
			MustSucceed(l.Arc.CompileProgram(ctx, arcs[0]))
		})

		It("Should rewrite both in an imported file", func(ctx SpecContext) {
			n := testutil.NewNode(ctx)
			store(ctx, n)
			storeModule(ctx, n, module)
			l := MustOpenContext(layer.Open(ctx, n))
			key := importArcText(ctx, n, l, "arc", "negation", importer)
			Expect(sourceOf(ctx, n, key)).To(Equal(expected))
			MustSucceed(l.Arc.CompileProgram(ctx, key))
		})
	})

	It("Should rewrite an imported file that uses a module that reads a path", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		plant := folder("plant")
		storeV062(ctx, n, []string{"raw"}, func(cs []channelv1.Channel) {
			cs[0].DataType, cs[0].Group = telem.Uint8T, &plant.Key
		}, plant)
		module := storeModule(ctx, n, "export func count() u8 { return raw }")
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, module)).
			To(Equal("export func count() u8 { return plant.raw }"))
		key := importArcText(ctx, n, l, "arc", "negation",
			"import m\nfunc f() i64 { return i64(-m.count()) }")
		Expect(sourceOf(ctx, n, key)).
			To(Equal("import m\nfunc f() i64 { return i64((0 - m.count())) }"))
		MustSucceed(l.Arc.CompileProgram(ctx, key))
	})

	It("Should rewrite an imported file", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		store(ctx, n)
		l := MustOpenContext(layer.Open(ctx, n))
		key := importArcText(ctx, n, l, "arc", "negation", text)
		Expect(sourceOf(ctx, n, key)).To(Equal(rewritten))
		MustSucceed(l.Arc.CompileProgram(ctx, key))
	})
})
