// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	folderv0 "github.com/synnaxlabs/synnax/pkg/service/arc/folder/versions/v0"
	arcv4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Built-in name upgrade", func() {
	const (
		castInLen = "func len() {v f32} f32 {\n    a series i64 := [3]\n" +
			"    return v + f32((series u64(a) * 2)[0])\n}\nin -> len() -> out"
		castInLen1 = "func len_1() {v f32} f32 {\n    a series i64 := [3]\n" +
			"    cast_in := a\n    cast_out := [u64(0)][0:len(cast_in)]\n" +
			"    for cast_i, cast_v := cast_in {\n" +
			"        cast_out[cast_i] = u64(cast_v)\n    }\n" +
			"    return v + f32((cast_out * 2)[0])\n}\nin -> len_1() -> out"
	)
	noEdit := func([]channelv1.Channel) {}

	DescribeTable("Should compile an upgraded Arc that declared the name",
		func(ctx SpecContext, src, expected string) {
			n := testutil.NewNode(ctx)
			storeV062(ctx, n, []string{"in", "out"}, noEdit)
			key := storeArcV062(ctx, n, src)
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(sourceOf(ctx, n, key)).To(Equal(expected))
			MustSucceed(l.Arc.CompileProgram(ctx, key))
		},
		Entry("for a function",
			"func select() {x f32} f32 {\n    return x * 2\n}\nin -> select() -> out",
			"func select_1() {x f32} f32 {\n    return x * 2\n}\n"+
				"in -> select_1() -> out"),
		Entry("for an input that a call names",
			"func f(len f32) {x f32} f32 {\n    return x * len\n}\n"+
				"in -> f(len=2.0) -> out",
			"func f(len_1 f32) {x f32} f32 {\n    return x * len_1\n}\n"+
				"in -> f(len_1=2.0) -> out"),
		Entry("for an output that a routing table names",
			"func f() {x f32} (len f32, b f32) {\n    len = x\n}\n"+
				"in -> f() -> {len: out}",
			"func f() {x f32} (len_1 f32, b f32) {\n    len_1 = x\n}\n"+
				"in -> f() -> {len_1: out}"),
		Entry("for a stage",
			"stage len {\n    1.0 -> out\n}\nin > 1 => len",
			"len_1 := stage {\n    1.0 -> out\n}\nin > 1 => len_1"),
		Entry("for a variable that holds the result of the function",
			"func f() {x f32} i64 {\n    len := len(\"abc\")\n    return len\n}\n"+
				"in -> f()",
			"func f() {x f32} i64 {\n    len_1 := len(\"abc\")\n    return len_1\n}\n"+
				"in -> f()"),
		Entry("for a function with a series cast, whose new text calls len",
			castInLen, castInLen1),
		Entry("for a function with a quotient that gets a unit now",
			"func len() {v f32} f32 {\n    return v / 2s\n}\nin -> len() -> out",
			"func len_1() {v f32} f32 {\n    return f32(v / 2s)\n}\n"+
				"in -> len_1() -> out"),
	)

	It("Should rename before the cast pass in an imported file", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"in", "out"}, noEdit)
		l := MustOpenContext(layer.Open(ctx, n))
		key := importArcV062(ctx, n, l, "arc", "file", castInLen)
		Expect(sourceOf(ctx, n, key)).To(Equal(castInLen1))
		MustSucceed(l.Arc.CompileProgram(ctx, key))
	})

	It("Should give a module and the Arc that calls it the same names", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		storeV062(ctx, n, []string{"in", "out"}, noEdit)
		automation := storeArcV062(
			ctx, n, "import m\nlen_1 := f32(2)\nin -> m.select(len=len_1) -> out",
		)
		root := folderv0.Directory{Key: uuid.New(), Name: "root"}
		storeFoldersV062(ctx, n, root)
		module := uuid.New()
		Expect(gorp.WrapWriter[arcv4.Key, *arcv4.Arc](n.DB).Set(ctx, &arcv4.Arc{
			Variant: arcv4.ModuleArc{Base: arcv4.Base{
				Key:       module,
				Name:      "m",
				Directory: &root.Key,
				Source: arcv4.Source{Variant: arcv4.TextSource{
					Text: text.Text{Doc: text.Create(
						"export func select(len f32) {x f32} f32 {\n    return x * len\n}",
					)},
				}},
			}},
		})).To(Succeed())
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(sourceOf(ctx, n, module)).To(Equal(
			"export func select(len_2 f32) {x f32} f32 {\n    return x * len_2\n}",
		))
		Expect(sourceOf(ctx, n, automation)).To(Equal(
			"import m\nlen_1 := f32(2)\nin -> m.select(len_2=len_1) -> out",
		))
		MustSucceed(l.Arc.CompileProgram(ctx, automation))
		imported := importArcV062(
			ctx, n, l, "arc", "file", "import m\nin -> m.select(len=3.0) -> out",
		)
		Expect(sourceOf(ctx, n, imported)).
			To(Equal("import m\nin -> m.select(len_2=3.0) -> out"))
	})

	DescribeTable("Should rename a name of a graph, which then becomes text",
		func(ctx SpecContext, f ir.Function, expected ...string) {
			n := testutil.NewNode(ctx)
			key := storeNamedArcV062(ctx, n, "drawing", arcv4.Source{
				Variant: arcv4.GraphSource{Graph: graph.Graph{
					Functions: ir.Functions{f},
				}},
			})
			MustOpenContext(layer.Open(ctx, n))
			raw := sourceOf(ctx, n, key)
			for _, part := range expected {
				Expect(raw).To(ContainSubstring(part))
			}
		},
		Entry("an input", ir.Function{
			Key:    "f",
			Body:   ir.Body{Raw: "{ x := len }"},
			Inputs: types.Params{{Name: "len", Type: types.F32()}},
		}, "func f(len_1 f32)", "x := len_1"),
		Entry("a function", ir.Function{
			Key: "select", Body: ir.Body{Raw: "{ x := 1 }"},
		}, "func select_1()"),
	)
})
