// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/graph/testutil"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
)

var channels = StaticResolver{
	{Name: "sensor", Kind: symbol.KindChannel, Type: types.Chan(types.F32()), ID: 1},
	{Name: "valve", Kind: symbol.KindChannel, Type: types.Chan(types.F32()), ID: 2},
	{Name: "vent", Kind: symbol.KindChannel, Type: types.Chan(types.F32()), ID: 3},
}

func compile(ctx context.Context, text string) ir.IR {
	GinkgoHelper()
	return MustSucceed(arc.CompileText(ctx, arc.Text{Raw: text}, NewRoot(channels))).IR
}

var _ = Describe("Diff", func() {
	DescribeTable("Should find no difference between programs that run alike",
		func(ctx SpecContext, a, b string) {
			Expect(testutil.Diff(
				NewRoot(channels),
				compile(ctx, a),
				compile(ctx, b),
			)).To(BeEmpty())
		},
		Entry("the same text", "sensor -> valve", "sensor -> valve"),
		Entry("flows in another order",
			"sensor -> valve\nsensor -> vent",
			"sensor -> vent\nsensor -> valve",
		),
		Entry("function bodies that differ in whitespace",
			"func f() {x f32} f32 { return x }\nsensor -> f() -> valve",
			"func f() {x f32} f32 {\n\treturn   x\n}\nsensor -> f() -> valve",
		),
		Entry("a deprecated function name",
			"import ( stable )\nsensor -> stable.for(duration=1) -> valve",
			"sensor -> stable_for(duration=1) -> valve",
		),
	)

	DescribeTable("Should not count a node with no edges that does nothing",
		func(ctx SpecContext, typ string) {
			a := compile(ctx, "sensor -> valve")
			b := compile(ctx, "sensor -> valve")
			b.Nodes = append(b.Nodes, ir.Node{Key: "unwired", Type: typ})
			Expect(testutil.Diff(NewRoot(channels), a, b)).To(BeEmpty())
		},
		Entry("a channel read", "on"),
		Entry("a constant", "constant"),
		Entry("a channel write", "write"),
	)

	DescribeTable("Should name the part of programs that do not run alike",
		func(ctx SpecContext, a, b, part string) {
			Expect(testutil.Diff(
				NewRoot(channels),
				compile(ctx, a),
				compile(ctx, b),
			)).To(HavePrefix(part + " differ"))
		},
		Entry("nodes", "sensor -> valve", "sensor -> vent", "nodes"),
		Entry("functions",
			"func f() {x f32} f32 { return x }\nsensor -> f() -> valve",
			"func f() {x f32} f32 { return x * 2 }\nsensor -> f() -> valve",
			"functions",
		),
	)
})
