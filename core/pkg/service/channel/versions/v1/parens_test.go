// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("TouchParens", func() {
	DescribeTable("Should make the paren of a declaration touch its name",
		func(old, want string) {
			Expect(v1.TouchParens(old)).To(Equal(want))
			MustSucceed(parser.Parse(want))
		},
		Entry("a function",
			"func greet (text str) str {\n    return text\n}",
			"func greet(text str) str {\n    return text\n}"),
		Entry("a function with its paren on the next line",
			"func greet\n(text str) str {\n    return text\n}",
			"func greet(text str) str {\n    return text\n}"),
		Entry("a function with no inputs",
			"func average () {first f64} f64 {\n    return first\n}",
			"func average() {first f64} f64 {\n    return first\n}"),
		Entry("a sequence",
			"sequence main (limit f64) {\n    stage a {\n        1 -> out\n    }\n}",
			"sequence main(limit f64) {\n    stage a {\n        1 -> out\n    }\n}"),
		Entry("a stage with its paren on the next line",
			"stage hold\n(limit f64) {\n    1 -> out\n}",
			"stage hold(limit f64) {\n    1 -> out\n}"),
	)

	DescribeTable("Should make the paren of a call touch its name",
		func(old, want string) {
			Expect(v1.TouchParens(old)).To(Equal(want))
			MustSucceed(parser.Parse(want))
		},
		Entry("in a return",
			"func f() i64 {\n    return twice (2)\n}",
			"func f() i64 {\n    return twice(2)\n}"),
		Entry("at the start of a statement",
			"func f() {\n    y := 1\n    show (y)\n}",
			"func f() {\n    y := 1\n    show(y)\n}"),
		Entry("of a module member",
			"func f() f64 {\n    return math.abs (x)\n}",
			"func f() f64 {\n    return math.abs(x)\n}"),
		Entry("at the start of a flow", "half (p) -> q", "half(p) -> q"),
		Entry("at the start of a flow after a flow",
			"a -> b + 1\nlen (ch) -> out",
			"a -> b + 1\nlen(ch) -> out"),
		Entry("of a module member at the start of a flow",
			"a -> b\nmath.abs (x) -> out",
			"a -> b\nmath.abs(x) -> out"),
		Entry("at the start of an item of a stage",
			"stage a {\n    half (p) -> q\n}",
			"stage a {\n    half(p) -> q\n}"),
		Entry("in parens", "(half (p) + 1.0) -> q", "(half(p) + 1.0) -> q"),
		Entry("after an operator", "p + half (p) -> q", "p + half(p) -> q"),
	)

	It("Should make the paren of a call in the body of a calculation touch", func() {
		body := v1.TouchParens("y := half (x)\nreturn twice (y)")
		Expect(body).To(Equal("y := half(x)\nreturn twice(y)"))
		MustSucceed(parser.ParseBody(body))
	})

	It("Should lex with the config that it is given", func() {
		cfg := parser.Config{AllowDashedNames: true}
		Expect(v1.TouchParens("return half (tank-pt)", cfg)).
			To(Equal("return half(tank-pt)"))
	})

	DescribeTable("Should leave the text as it is",
		func(src string) {
			Expect(v1.TouchParens(src)).To(Equal(src))
		},
		Entry("a paren after a name that follows an arrow",
			"stage a {\n    1 -> valve (p > 5) => next\n}"),
		Entry("a paren after a function that follows an arrow",
			"tick -> greet (\"hello\") -> out"),
		Entry("a paren after a module member that follows an arrow",
			"sensor -> stable.for (1s) -> out"),
		Entry("a paren after a name that follows a transition", "tick => main (\"a\")"),
		Entry("a paren after a name in a routing table", "tick -> {output: greet (1)}"),
		Entry("parens that touch",
			"func greet(text str) {tick u8} str {\n    return text\n}\n"+
				"tick -> greet(\"hello\") -> out"),
		Entry("a paren on the next line of a flow", "1 -> valve\n(p > 5) => next"),
		Entry("a paren on the next line in a function",
			"func f() i64 {\n    n := twice\n    (2)\n    return n\n}"),
		Entry("an empty list of a stage", "stage hold () {\n    1 -> out\n}"),
		Entry("a paren after a keyword", "func f() {\n    if (x > 1) {\n    }\n}"),
		Entry("a cast", "func f() f64 {\n    return f64 (x)\n}"),
		Entry("a comment before the paren", "half /* raw */ (p) -> q"),
	)
})

var _ = Describe("NewParenMigration", func() {
	It("Should make the parens of each stored calculation touch", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		calculation := v1.Channel{
			Name:        "calc",
			Leaseholder: 1,
			LocalKey:    5,
			Expression:  "return math.abs (x)",
		}
		plain := v1.Channel{Name: "plain", Leaseholder: 1, LocalKey: 6}
		Expect(gorp.WrapWriter[v1.Key, *v1.Channel](db).Set(ctx, &calculation, &plain)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Channel",
			Migrations: []gorp.Migration{v1.NewParenMigration(parser.Config{})},
		})).To(Succeed())
		var out []v1.Channel
		Expect(gorp.BindValues(
			gorp.NewRetrieve[v1.Key, *v1.Channel]().
				Where(gorp.MatchKeys[v1.Key, *v1.Channel](calculation.Key(), plain.Key())),
			&out,
		).Exec(ctx, db)).To(Succeed())
		Expect(out).To(HaveLen(2))
		Expect(out[0].Expression).To(Equal("return math.abs(x)"))
		Expect(out[1].Expression).To(BeEmpty())
	})
})
