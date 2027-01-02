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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Builtins", func() {
	program := func(src string) v1.Source {
		return v1.Source{Text: src, Form: v1.FormProgram}
	}
	module := func(src string) v1.Source {
		return v1.Source{Text: src, Form: v1.FormModule}
	}
	// renamesOf returns the renames of a Core with float64 channels named channels.
	renamesOf := func(db *gorp.DB, channels ...string) *v1.Renames {
		GinkgoHelper()
		byKey := make(map[v1.Key]v1.TextChannel, len(channels))
		for i, name := range channels {
			byKey[v1.Key(i+1)] = v1.TextChannel{Name: name, DataType: telem.Float64T}
		}
		return MustSucceed(v1.DashRename(db, byKey))
	}
	// rewriteAll returns what the rewriter of srcs makes of each of them.
	rewriteAll := func(
		ctx context.Context,
		channels []string,
		srcs ...v1.Source,
	) []v1.Result {
		GinkgoHelper()
		db := DeferClose(gorp.Wrap(memkv.New()))
		b := v1.NewBuiltins(renamesOf(db, channels...), stl.NewSymbols(), srcs)
		return MustSucceed(b.RewriteAll(ctx, srcs))
	}

	It("Should give each built-in name its own new name", func() {
		db := DeferClose(gorp.Wrap(memkv.New()))
		b := v1.NewBuiltins(renamesOf(db, "len_1"), stl.NewSymbols(), nil)
		Expect(v1.BuiltinNames()).To(ConsistOf("len", "select"))
		Expect(b.Name("len")).To(Equal("len_2"))
		Expect(b.Name("select")).To(Equal("select_1"))
	})

	DescribeTable("Should give a declaration and its uses a new name",
		func(ctx SpecContext, src, expected string) {
			res := rewriteAll(ctx, []string{"in", "out"}, program(src))[0]
			Expect(res.Parsed).To(BeTrue())
			Expect(res.Text).To(Equal(expected))
		},
		Entry("a variable", "len := 1\ny := len + 1", "len_1 := 1\ny := len_1 + 1"),
		Entry("a stateful variable",
			"func f() i64 {\n    len $= 0\n    len += 1\n    return len\n}",
			"func f() i64 {\n    len_1 $= 0\n    len_1 += 1\n    return len_1\n}"),
		Entry("a loop variable",
			"func f() {\n    for len := range(3) {\n        x := len\n    }\n}",
			"func f() {\n    for len_1 := range(3) {\n        x := len_1\n    }\n}"),
		Entry("a function that a flow calls",
			"func select() {v f64} f64 {\n    return v\n}\nin -> select() -> out",
			"func select_1() {v f64} f64 {\n    return v\n}\n"+
				"in -> select_1() -> out"),
		Entry("a stage",
			"stage len() {\n    1.0 -> out\n}\nin > 1 => len()",
			"stage len_1() {\n    1.0 -> out\n}\nin > 1 => len_1()"),
		Entry("an input and its name in a call",
			"func f(len f64) f64 {\n    return len\n}\ny := f(len=2.0)",
			"func f(len_1 f64) f64 {\n    return len_1\n}\ny := f(len_1=2.0)"),
		Entry("the second input of a call in a flow",
			"func f(a f64, len f64) {v f64} f64 {\n    return v * len\n}\n"+
				"in -> f(a=1.0, len=2.0) -> out",
			"func f(a f64, len_1 f64) {v f64} f64 {\n    return v * len_1\n}\n"+
				"in -> f(a=1.0, len_1=2.0) -> out"),
		Entry("an output and its key in a routing table",
			"func f() {v f64} (len f64, b f64) {\n    len = v\n}\n"+
				"in -> f() -> {len: out}",
			"func f() {v f64} (len_1 f64, b f64) {\n    len_1 = v\n}\n"+
				"in -> f() -> {len_1: out}"),
		Entry("a use in a format string",
			"func f(len f64) str {\n    return f\"len {len}\"\n}",
			"func f(len_1 f64) str {\n    return f\"len {len_1}\"\n}"),
		Entry("both names",
			"len := 1\nselect := len", "len_1 := 1\nselect_1 := len_1"),
		Entry("beside a new name that the text holds",
			"len_1 := 1\nlen := 2\ny := len + len_1",
			"len_1 := 1\nlen_2 := 2\ny := len_2 + len_1"),
		Entry("the alias of an import",
			"import lib as len\ny := len.f()", "import lib as len_1\ny := len_1.f()"),
		Entry("the module of an import",
			"import len\ny := len.f()", "import len as len_1\ny := len_1.f()"),
		Entry("the module of an import in a folder with the name",
			"import len.select\ny := select.f()",
			"import len.select as select_1\ny := select_1.f()"),
		Entry("the input of a function of a module",
			"import lib\ny := lib.f(len=2.0)", "import lib\ny := lib.f(len_1=2.0)"),
		Entry("the output of a function of a module",
			"import lib\nin -> lib.f() -> {len: out}",
			"import lib\nin -> lib.f() -> {len_1: out}"),
	)

	DescribeTable("Should keep each call of the function",
		func(ctx SpecContext, src, expected string) {
			Expect(rewriteAll(ctx, []string{"in"}, program(src))[0].Text).
				To(Equal(expected))
		},
		Entry("in the value of a variable with the name",
			"func f(s str) i64 {\n    len := len(s)\n    return len\n}",
			"func f(s str) i64 {\n    len_1 := len(s)\n    return len_1\n}"),
		Entry("in another function than the one that declares it",
			"func f(len f64) {}\nfunc g(s str) i64 {\n    return len(s)\n}",
			"func f(len_1 f64) {}\nfunc g(s str) i64 {\n    return len(s)\n}"),
		Entry("beside an import that binds the name",
			"import len\nfunc g(s str) i64 {\n    return len(s)\n}",
			"import len as len_1\nfunc g(s str) i64 {\n    return len(s)\n}"),
	)

	DescribeTable("Should not change a text with no such declaration",
		func(ctx SpecContext, src string) {
			Expect(rewriteAll(ctx, []string{"len", "out"}, program(src))[0]).
				To(Equal(v1.Result{Text: src, Parsed: true}))
		},
		Entry("a text without the names", "x := 1"),
		Entry("a call in a flow",
			"out > 1.0 -> select() -> {true: 1.0 -> out}"),
		Entry("a channel", "len -> out"),
		Entry("a channel in quotes", "'len' -> out"),
		Entry("a member of a module", "import lib\ny := lib.len()"),
		Entry("a folder of modules", "import len.lib\ny := lib.f()"),
		Entry("the module of an import with an alias",
			"import len as l\ny := l.f()"),
	)

	It("Should keep an exported declaration and its uses", func(ctx SpecContext) {
		res := rewriteAll(ctx, nil,
			module("export func len(select f64) f64 {\n    return select\n}\n"+
				"func g() f64 {\n    return len(select=1.0)\n}"),
			program("import lib\ny := lib.len(select=2.0)"),
		)
		Expect(res[0].Text).To(Equal(
			"export func len(select_1 f64) f64 {\n    return select_1\n}\n" +
				"func g() f64 {\n    return len(select_1=1.0)\n}",
		))
		Expect(res[1].Text).To(Equal("import lib\ny := lib.len(select_1=2.0)"))
	})

	It("Should give all texts one name, which no channel holds", func(ctx SpecContext) {
		res := rewriteAll(ctx, []string{"len_1"},
			module("export func f(len f64) f64 {\n    return len\n}"),
			program("import lib\nlen_2 := 1.0\ny := lib.f(len=len_2)"),
		)
		Expect(
			res[0].Text,
		).To(Equal("export func f(len_3 f64) f64 {\n    return len_3\n}"))
		Expect(
			res[1].Text,
		).To(Equal("import lib\nlen_2 := 1.0\ny := lib.f(len_3=len_2)"))
	})

	It("Should rename an input of a graph function in its body", func(
		ctx SpecContext,
	) {
		res := rewriteAll(ctx, nil, v1.Source{
			Text:     "{ return len }",
			Form:     v1.FormBody,
			Function: "f",
			Inputs:   types.Params{{Name: "len", Type: types.F64()}},
		})[0]
		Expect(res.Text).To(Equal("{ return len_1 }"))
	})

	It("Should keep a text that does not parse", func(ctx SpecContext) {
		Expect(rewriteAll(ctx, nil, program("len := := 1"))[0]).
			To(Equal(v1.Result{Text: "len := := 1"}))
	})

	It("Should fail on a text of an unknown form", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		srcs := []v1.Source{{Text: "len := 1", Form: v1.Form(99)}}
		b := v1.NewBuiltins(renamesOf(db), stl.NewSymbols(), srcs)
		Expect(b.RewriteAll(ctx, srcs)).Error().
			To(MatchError(ContainSubstring("unknown text form 99")))
	})

	Describe("NewFileBuiltins", func() {
		rewriteFile := func(
			ctx context.Context,
			db *gorp.DB,
			src string,
		) string {
			GinkgoHelper()
			srcs := []v1.Source{program(src)}
			b := MustSucceed(v1.NewFileBuiltins(
				renamesOf(db), stl.NewSymbols(), srcs, db,
			))
			return MustSucceed(b.RewriteAll(ctx, srcs))[0].Text
		}

		It("Should use the first name when the Core has none", func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			Expect(rewriteFile(ctx, db, "len := 1")).To(Equal("len_1 := 1"))
		})

		It("Should use the names of the Core", func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			core := v1.NewBuiltins(renamesOf(db, "len_1"), stl.NewSymbols(), nil)
			Expect(core.Store(ctx, db)).To(Succeed())
			Expect(rewriteFile(ctx, db, "len := 1\nselect := len")).
				To(Equal("len_2 := 1\nselect_1 := len_2"))
		})

		It("Should use the name of the Core only for a module when the file holds it",
			func(ctx SpecContext) {
				db := DeferClose(gorp.Wrap(memkv.New()))
				Expect(rewriteFile(ctx, db,
					"import lib\nlen_1 := 1.0\nlen := 2.0\ny := lib.f(len=len)",
				)).To(Equal(
					"import lib\nlen_1 := 1.0\nlen_2 := 2.0\ny := lib.f(len_1=len_2)",
				))
			})
	})
})
