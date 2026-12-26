// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/symbol"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/types"
)

var _ = Describe("A read-only channel", func() {
	compile := func(ctx SpecContext, text string) error {
		root := NewRoot(StaticResolver{
			{
				Name: "clock",
				Kind: symbol.KindChannel,
				Type: types.ReadChan(types.TimeStamp()),
				ID:   1,
			},
			{
				Name: "stamp",
				Kind: symbol.KindChannel,
				Type: types.Chan(types.TimeStamp()),
				ID:   2,
			},
		})
		_, err := arc.CompileText(ctx, arc.Text{Raw: text}, root)
		return err
	}

	DescribeTable("Should fail the compile of a write",
		func(ctx SpecContext, text string) {
			Expect(compile(ctx, text)).To(MatchError(ContainSubstring("read-only")))
		},
		Entry("in a flow", "stamp -> clock"),
		Entry("in a function", "func f() {\n    clock = stamp\n}\n\nstamp -> f()"),
		Entry("in a stage",
			"sequence {\n    stage {\n        stamp -> clock\n    }\n}"),
		Entry("through a variable",
			"func f() {\n    c := clock\n    c = stamp\n}\n\nstamp -> f()"),
		Entry("through an input",
			"func f(c chan i64 ns) {\n    c = stamp\n}\n\nstamp -> f(c=clock)"),
		Entry("through a variable that holds an input",
			"func f(c chan i64 ns) {\n    d := c\n    d = stamp\n}\n\n"+
				"stamp -> f(c=clock)"),
		Entry("in a routing table",
			"func f() (a i64 ns) {\n    a = stamp\n}\n\nstamp -> f() -> {a: clock}"),
	)

	DescribeTable("Should compile a read",
		func(ctx SpecContext, text string) {
			Expect(compile(ctx, text)).To(Succeed())
		},
		Entry("in a flow", "clock -> stamp"),
		Entry("beside a write through a variable that holds an input",
			"func f(c chan i64 ns) {\n    d := c\n    d = clock\n}\n\n"+
				"clock -> f(c=stamp)"),
		Entry("in a function", "func f() {\n    stamp = clock\n}\n\nclock -> f()"),
		Entry("in an expression",
			"func f() {\n    if clock > stamp {\n        stamp = clock\n    }\n}\n\n"+
				"clock -> f()"),
		Entry("by time.of", "import time\n\ntime.of(clock) -> stamp"),
		Entry("through a channel input",
			"func f(c chan i64 ns) {\n    stamp = c\n}\n\nclock -> f(c=clock)"),
	)
})
