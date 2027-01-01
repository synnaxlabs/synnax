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

var _ = Describe("HoldStructs", func() {
	const held = v1.HeldStruct

	DescribeTable("Should replace each name struct",
		func(src, expected string) {
			Expect(v1.HoldStructs(src)).To(Equal(expected))
			Expect(v1.HoldStructs(expected)).To(Equal(expected))
		},
		Entry("a use", "x := struct * 2", "x := "+held+" * 2"),
		Entry("a function", "func struct() {}", "func "+held+"() {}"),
		Entry("a use before a call on the next line",
			"trig => struct\nfoo{} -> out", "trig => "+held+"\nfoo{} -> out"),
		Entry("a member of a module", "x := lib.struct()", "x := lib."+held+"()"),
		Entry("a placeholder of a format string",
			`x := f"é{struct}"`, `x := f"é{`+held+`}"`),
		Entry("a use after a comment",
			"// struct é\nx := struct", "// struct é\nx := "+held),
		Entry("a subtraction", "x := struct-1", "x := "+held+"-1"),
	)

	DescribeTable("Should keep a text with no name struct as it is",
		func(src string) { Expect(v1.HoldStructs(src)).To(Equal(src)) },
		Entry("no text", ""),
		Entry("a longer name", "x := structure + my_struct"),
		Entry("a comment", "// struct\nx := 1 /* struct */"),
		Entry("a string", `x := "struct {struct}"`),
		Entry("the text of a format string", `x := f"struct {y}"`),
		Entry("a quoted channel", "x := 'struct' * 2"),
		Entry("a name with a dash", "func struct-fn() {}"),
		Entry("a declaration", "struct Point { x f64 }"),
		Entry("an exported declaration", "export struct Point { x f64 }"),
		Entry("a declaration after another line", "x := 1\nstruct Point { x f64 }"),
	)
})

var _ = Describe("HoldStructMigration", func() {
	It("Should hold each name struct of each stored calculation", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		stored := []*v1.Channel{
			{Name: "calc", Leaseholder: 1, LocalKey: 5, Expression: "return struct"},
			{Name: "plain", Leaseholder: 1, LocalKey: 6},
		}
		Expect(gorp.WrapWriter[v1.Key, *v1.Channel](db).Set(ctx, stored...)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Channel",
			Migrations: []gorp.Migration{v1.HoldStructMigration},
		})).To(Succeed())
		var out []v1.Channel
		Expect(gorp.BindValues(
			gorp.NewRetrieve[v1.Key, *v1.Channel]().
				Where(gorp.MatchKeys[v1.Key, *v1.Channel](
					stored[0].Key(), stored[1].Key(),
				)),
			&out,
		).Exec(ctx, db)).To(Succeed())
		Expect(out).To(HaveLen(2))
		Expect(out[0].Expression).To(Equal("return " + v1.HeldStruct))
		Expect(out[1].Expression).To(BeEmpty())
	})
})

var _ = Describe("StructName", func() {
	It("Should return struct_1 until a name is recorded", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		Expect(v1.StructName(db)).To(Equal("struct_1"))
		Expect(v1.SetStructName(ctx, db, "struct_3")).To(Succeed())
		Expect(v1.StructName(db)).To(Equal("struct_3"))
	})
})

var _ = Describe("NewFileStructs", func() {
	DescribeTable("Should use the name of the Core where the file can",
		func(ctx SpecContext, shared, src, expected, name string) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			renames := MustSucceed(v1.DashRename(db, nil))
			srcs := []v1.Source{{Text: v1.HoldStructs(src), Form: v1.FormProgram}}
			s := v1.NewFileStructs(renames, stl.NewSymbols(), srcs, shared)
			Expect(MustSucceed(s.RewriteAll(ctx, srcs))[0].Text).To(Equal(expected))
			Expect(s.Name()).To(Equal(name))
			Expect(s.ModuleName()).To(Equal(shared))
		},
		Entry("for each name", "struct_2",
			"import lib\nstruct := 1.0\ny := lib.struct() + struct",
			"import lib\nstruct_2 := 1.0\ny := lib.struct_2() + struct_2", "struct_2"),
		Entry("for a module member alone when the file holds the name", "struct_1",
			"import lib\nstruct_1 := 1.0\nstruct := 2.0\ny := lib.struct() + struct",
			"import lib\nstruct_1 := 1.0\nstruct_2 := 2.0\n"+
				"y := lib.struct_1() + struct_2", "struct_2"),
		Entry("for a module that the file imports beside its own name", "struct_1",
			"import struct\nstruct_1 := 1.0\ny := struct.struct() + struct_1",
			"import struct_1 as struct_2\nstruct_1 := 1.0\n"+
				"y := struct_2.struct_1() + struct_1", "struct_2"),
		Entry("for a module in a folder of the Core", "struct_1",
			"import (\n    struct.lib\n    lib.struct\n)\n"+
				"struct_1 := 1.0\ny := lib.f() + struct.f()",
			"import (\n    struct_1.lib\n    lib.struct_1 as struct_2\n)\n"+
				"struct_1 := 1.0\ny := lib.f() + struct_2.f()", "struct_2"),
		Entry("for an alias that the file gives", "struct_1",
			"import authority.struct as struct\nstruct_1 := 1.0\ny := struct.f()",
			"import authority.struct_1 as struct_2\nstruct_1 := 1.0\n"+
				"y := struct_2.f()", "struct_2"),
	)
})

var _ = Describe("Structs", func() {
	program := func(text string) v1.Source {
		return v1.Source{Text: text, Form: v1.FormProgram}
	}
	// rewriteAll holds and rewrites srcs, all the texts of a Core that holds channels,
	// keyed from 1 in order.
	rewriteAll := func(
		ctx context.Context,
		channels []string,
		srcs ...v1.Source,
	) []v1.Result {
		GinkgoHelper()
		db := DeferClose(gorp.Wrap(memkv.New()))
		byKey := make(map[v1.Key]v1.TextChannel, len(channels))
		for i, name := range channels {
			byKey[v1.Key(i+1)] = v1.TextChannel{Name: name, DataType: telem.Float64T}
		}
		for i := range srcs {
			srcs[i].Text = v1.HoldStructs(srcs[i].Text)
		}
		renames := MustSucceed(v1.DashRename(db, byKey))
		s := v1.NewStructs(renames, stl.NewSymbols(), srcs)
		return MustSucceed(s.RewriteAll(ctx, srcs))
	}

	It("Should fail on a text of an unknown form", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		srcs := []v1.Source{{Text: v1.HeldStruct + " := 1", Form: v1.Form(99)}}
		s := v1.NewStructs(MustSucceed(v1.DashRename(db, nil)), stl.NewSymbols(), srcs)
		Expect(s.RewriteAll(ctx, srcs)).Error().
			To(MatchError(ContainSubstring("unknown text form 99")))
	})

	DescribeTable("Should give a name that the text declares a new name",
		func(ctx SpecContext, src, expected string) {
			res := rewriteAll(ctx, nil, program(src))[0]
			Expect(res.Parsed).To(BeTrue())
			Expect(res.Text).To(Equal(expected))
		},
		Entry("a variable", "struct := 1\ny := struct + 1",
			"struct_1 := 1\ny := struct_1 + 1"),
		Entry("a function", "func struct() f64 {\n    return 1.0\n}\ny := struct()",
			"func struct_1() f64 {\n    return 1.0\n}\ny := struct_1()"),
		Entry("an input and its name in a call",
			"func f(struct f64) f64 {\n    return struct\n}\ny := f(struct=2.0)",
			"func f(struct_1 f64) f64 {\n    return struct_1\n}\ny := f(struct_1=2.0)"),
		Entry("an output",
			"func f(x f64) (struct f64) {\n    struct = x\n}",
			"func f(x f64) (struct_1 f64) {\n    struct_1 = x\n}"),
		Entry("a loop variable",
			"func f() {\n    for struct := range(3) {\n        x := struct\n    }\n}",
			"func f() {\n    for struct_1 := range(3) {\n"+
				"        x := struct_1\n    }\n}"),
		Entry("a stateful variable",
			"func f() i64 {\n    struct $= 0\n    struct += 1\n    return struct\n}",
			"func f() i64 {\n    struct_1 $= 0\n    struct_1 += 1\n"+
				"    return struct_1\n}"),
		Entry("a module and its members",
			"import struct\ny := struct.f()", "import struct_1\ny := struct_1.f()"),
		Entry("an alias of a module",
			"import lib as struct\ny := struct.f()",
			"import lib as struct_1\ny := struct_1.f()"),
		Entry("a folder of modules",
			"import struct.lib\ny := lib.f()", "import struct_1.lib\ny := lib.f()"),
		Entry("a member of a module",
			"import lib\ny := lib.struct()", "import lib\ny := lib.struct_1()"),
		Entry("a use in a format string",
			"func f(struct f64) str {\n    return f\"struct {struct}\"\n}",
			"func f(struct_1 f64) str {\n    return f\"struct {struct_1}\"\n}"),
		Entry("a new name that the text holds",
			"struct_1 := 1\nstruct := 2\ny := struct + struct_1",
			"struct_1 := 1\nstruct_2 := 2\ny := struct_2 + struct_1"),
		Entry("comments and strings",
			"struct := 1 // struct\ny := \"struct\" /* struct */",
			"struct_1 := 1 // struct\ny := \"struct\" /* struct */"),
	)

	DescribeTable("Should follow what each name read beside a channel struct",
		func(ctx SpecContext, src, expected string) {
			res := rewriteAll(ctx, []string{"struct", "out"}, program(src))[0]
			Expect(res.Text).To(Equal(expected))
		},
		Entry("a read", "y := struct * 2", "y := 'struct' * 2"),
		Entry("a flow", "struct -> out", "'struct' -> out"),
		Entry("a write", "1.0 -> struct", "1.0 -> 'struct'"),
		Entry("a write in a function",
			"func f() {\n    struct = 1.0\n}", "func f() {\n    'struct' = 1.0\n}"),
		Entry("the authority of the channel",
			"authority (struct 200)\n1.0 -> struct",
			"authority ('struct' 200)\n1.0 -> 'struct'"),
		Entry("a format string",
			"func f() str {\n    return f\"{struct}\"\n}",
			"func f() str {\n    return f\"{'struct'}\"\n}"),
		Entry("a raw format string",
			"func f() str {\n    return rf\"{struct}\"\n}",
			"func f() str {\n    return rf\"{'struct'}\"\n}"),
		Entry(
			"a function that hides the channel in its body",
			"func f(struct f64) f64 {\n    return struct\n}\nstruct -> f() -> out",
			"func f(struct_1 f64) f64 {\n    return struct_1\n}\n"+
				"'struct' -> f() -> out",
		),
		Entry(
			"an input with the channel as its value",
			"func f(struct f64) f64 {\n    return struct\n}\ny := f(struct=struct)",
			"func f(struct_1 f64) f64 {\n    return struct_1\n}\n"+
				"y := f(struct_1='struct')",
		),
		Entry("a member of a module",
			"import lib\ny := lib.struct() + struct",
			"import lib\ny := lib.struct_1() + 'struct'"),
	)

	// A v0.62 Core ran each of these programs with the value of the variable, which is
	// 0 above its declaration.
	DescribeTable("Should read a variable that the text declares below the use",
		func(ctx SpecContext, src, expected string, line, column int) {
			res := rewriteAll(ctx, []string{"struct", "out"}, program(src))[0]
			Expect(res.Text).To(Equal(expected))
			Expect(res.References).To(HaveExactElements(SatisfyAll(
				HaveField("Name", "struct"),
				HaveField("Line", line),
				HaveField("Column", column),
				HaveField("Captured", true),
				HaveField("Kept", true),
			)))
		},
		Entry("in a function",
			"func f() f64 {\n    x := struct + 1\n    struct := 5.0\n    return x\n}",
			"func f() f64 {\n    x := struct_1 + 1\n    struct_1 := 5.0\n"+
				"    return x\n}",
			2, 9),
		Entry("in its own value",
			"func f() f64 {\n    struct := struct * 2\n    return struct\n}",
			"func f() f64 {\n    struct_1 := struct_1 * 2\n    return struct_1\n}",
			2, 16),
	)

	DescribeTable("Should read the channel where no later variable takes the name",
		func(ctx SpecContext, src, expected string) {
			res := rewriteAll(ctx, []string{"struct", "out"}, program(src))[0]
			Expect(res.Text).To(Equal(expected))
			Expect(res.References).To(BeEmpty())
		},
		Entry("in an alias at the top level",
			"y := struct\nstruct := 1", "y := 'struct'\nstruct_1 := 1"),
		Entry("above a block that declares it",
			"func f() f64 {\n    x := struct\n    if true {\n"+
				"        struct := 1.0\n        x = struct\n    }\n    return x\n}",
			"func f() f64 {\n    x := 'struct'\n    if true {\n"+
				"        struct_1 := 1.0\n        x = struct_1\n    }\n"+
				"    return x\n}"),
	)

	It("Should skip a new name that a channel holds", func(ctx SpecContext) {
		res := rewriteAll(ctx, []string{"struct_1"}, program("struct := 1"))[0]
		Expect(res.Text).To(Equal("struct_2 := 1"))
	})

	It("Should put the name of a missing channel in quotes", func(ctx SpecContext) {
		res := rewriteAll(ctx, nil, program("y := struct * 2"))[0]
		Expect(res.Text).To(Equal("y := 'struct' * 2"))
	})

	It("Should give an export and its uses in other texts one name", func(
		ctx SpecContext,
	) {
		res := rewriteAll(ctx, nil,
			v1.Source{
				Text: "export func struct() f64 {\n    return 1.0\n}",
				Form: v1.FormModule,
			},
			program("import lib\nstruct_1 := 2.0\ny := lib.struct() + struct_1"),
		)
		Expect(res[0].Text).To(Equal("export func struct_2() f64 {\n    return 1.0\n}"))
		Expect(res[1].Text).To(Equal(
			"import lib\nstruct_1 := 2.0\ny := lib.struct_2() + struct_1",
		))
	})

	It("Should rewrite a calculation", func(ctx SpecContext) {
		res := rewriteAll(ctx, []string{"struct"}, v1.Source{
			Text: "struct2 := struct\nreturn struct2", Form: v1.FormCalculation,
		})[0]
		Expect(res.Text).To(Equal("struct2 := 'struct'\nreturn struct2"))
	})

	It("Should give an input of a graph function its new name in the body", func(
		ctx SpecContext,
	) {
		res := rewriteAll(ctx, []string{"struct"}, v1.Source{
			Text:     "{ return struct }",
			Form:     v1.FormBody,
			Function: "f",
			Inputs:   types.Params{{Name: v1.HeldStruct, Type: types.F64()}},
		})[0]
		Expect(res.Text).To(Equal("{ return struct_1 }"))
	})

	It("Should keep a text that does not parse", func(ctx SpecContext) {
		res := rewriteAll(ctx, []string{"struct"}, program("x := := struct"))[0]
		Expect(res.Parsed).To(BeFalse())
		Expect(res.Text).To(Equal("x := := struct"))
	})

	It("Should keep a text with no name struct as it is", func(ctx SpecContext) {
		const src = "x := 'struct' -  structure // struct"
		Expect(rewriteAll(ctx, []string{"struct"}, program(src))[0]).
			To(Equal(v1.Result{Text: src, Parsed: true}))
	})

	DescribeTable("Should leave a name with a dash for Dashes",
		func(ctx SpecContext, channels []string, src, expected string) {
			res := rewriteAll(ctx, channels, program(src))[0]
			Expect(res.Text).To(Equal(expected))
		},
		Entry("a channel", []string{"struct-1"}, "x := struct-1", "x := struct-1"),
		Entry("a channel beside another read",
			[]string{"struct-1", "struct"},
			"x := struct-1 + struct", "x := struct-1 + 'struct'"),
		Entry("a subtraction from a channel",
			[]string{"struct"}, "x := struct-1", "x := 'struct'-1"),
		Entry("a subtraction from a variable",
			nil, "struct := 2\nx := struct-1", "struct_1 := 2\nx := struct_1-1"),
		Entry("a name of the text beside a name struct",
			nil,
			"func struct-fn() {}\nstruct := 1",
			"func struct-fn() {}\nstruct_1 := 1"),
	)
})
