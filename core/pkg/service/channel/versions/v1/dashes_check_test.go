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
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Check: the subtractions of a Core with default names", func() {
	program := func(text string) v1.Source {
		return v1.Source{Text: text, Form: v1.FormProgram}
	}
	// function returns a program with a function of params that returns expr.
	function := func(params, expr string) v1.Source {
		return program(
			"import lib\nimport math\nfunc f(" + params + ") f64 {\n    return " +
				expr + "\n}",
		)
	}
	// Only a subtraction compiles in each of these texts on v0.62.
	DescribeTable("Should keep the text",
		func(ctx SpecContext, src v1.Source, channels ...string) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			byKey := make(map[v1.Key]v1.TextChannel, len(channels))
			for i, name := range channels {
				byKey[v1.Key(i+1)] = v1.TextChannel{
					Name: name, DataType: telem.Float64T,
				}
			}
			srcs := []v1.Source{src}
			d := MustSucceed(v1.NewDashes(
				ctx, MustSucceed(v1.DashRename(db, byKey)), stl.NewSymbols(), srcs,
			))
			Expect(MustSucceed(d.RewriteAll(ctx, srcs))[0].Text).To(Equal(src.Text))
		},
		Entry("a member less an i8", function("n f32", "lib.limit-i8(n)")),
		Entry("a member less an i16", function("n f32", "lib.limit-i16(n)")),
		Entry("a member less an i32", function("n f32", "lib.limit-i32(n)")),
		Entry("a member less an i64", function("n f32", "lib.limit-i64(n)")),
		Entry("a member less a u8", function("n f32", "lib.limit-u8(n)")),
		Entry("a member less a u16", function("n f32", "lib.limit-u16(n)")),
		Entry("a member less a u32", function("n f32", "lib.limit-u32(n)")),
		Entry("a member less a u64", function("n f32", "lib.limit-u64(n)")),
		Entry("a member less an f32", function("n f64", "lib.limit-f32(n)")),
		Entry("a member less an f64", function("n f32", "lib.limit-f64(n)")),
		Entry("a member less a cast of a channel",
			program("import lib\nx := lib.limit-f64(a)"), "a"),
		Entry("a constant of a built-in module less a cast",
			function("n f32", "math.inf-f64(n)")),
		Entry("a member less a length", function("s series f64", "lib.limit-len(s)")),
		Entry("a member less a call of a built-in module",
			function("s series f64", "lib.limit-math.avg(s)")),
		Entry("a member less a call of a function of the text",
			program("import lib\nfunc g() f64 {\n    return 1.0\n}\n"+
				"x := lib.limit-g()")),
		Entry("a member less a parameter", function("n f64", "lib.limit-n")),
		Entry("a member less two parameters",
			function("n f64, k f64", "lib.limit-n-k")),
		Entry("a member less a parameter less a cast",
			function("n f64, k f32", "lib.limit-n-f64(k)")),
		Entry("a member less a local", program("import lib\nfunc f() f64 {\n"+
			"    n := 1.0\n    return lib.limit-n\n}")),
		Entry("a member less a stateful variable", program("import lib\n"+
			"func f() f64 {\n    n $= 1.0\n    n = lib.limit-n\n    return n\n}")),
		Entry("a member less a loop variable", program("import lib\n"+
			"func f() i64 {\n    t := i64(0)\n    for i := range(3) {\n"+
			"        t = lib.limit-i\n    }\n    return t\n}")),
		Entry("a member less a config of its function",
			program("import lib\nfunc f(n f64) {t f64} f64 {\n"+
				"    return lib.limit-t\n}")),
		Entry("a member less a channel", program("import lib\nx := lib.limit-a"), "a"),
		Entry("a member less another member of the module",
			function("", "lib.limit-lib.step")),
		Entry("a member less a member of another module",
			program("import lib\nimport other\nx := lib.limit-other.step")),
		Entry("a member less a member of a module with an alias",
			program("import lib\nimport other as o\nx := lib.limit-o.step")),
		Entry("a member less a number", function("", "lib.limit-1")),
		Entry("a member less a number with an exponent",
			function("", "lib.limit-1e3")),
		Entry("a member less a duration", program("import lib\nx := lib.limit-10ms")),
		Entry("a cast in a format string",
			program("import lib\nx := 1\ns := f\"{lib.limit-i64(x)}\"")),
		Entry("an input of a graph function", v1.Source{
			Text: "{ return lib.limit-n }", Form: v1.FormBody, Function: "scale",
			Inputs:  types.Params{{Name: "n", Type: types.F64()}},
			Outputs: types.Params{{Name: "output", Type: types.F64()}},
		}),
		Entry("a cast of an input of a graph function", v1.Source{
			Text: "{ return lib.limit-f64(n) }", Form: v1.FormBody, Function: "scale",
			Inputs:  types.Params{{Name: "n", Type: types.F32()}},
			Outputs: types.Params{{Name: "output", Type: types.F64()}},
		}),
		Entry("a cast in a module that exports it", v1.Source{
			Text: "import lib\nexport func f(n f32) f64 {\n" +
				"    return lib.limit-f64(n)\n}",
			Form: v1.FormModule,
		}),
		Entry("a channel less a cast in a calculation", v1.Source{
			Text: "return a-f64(b)", Form: v1.FormCalculation,
		}, "a", "b"),
		Entry("a channel less a cast, beside a name that a channel holds",
			program("x := a-b + a-f64(b)"), "a", "b", "a-b"),
	)
})
