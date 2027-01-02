// Copyright 2027 Synnax Labs, Inc.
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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Negations", func() {
	modules := map[string]string{
		"lib":      "export func total() u8 { return 5 }",
		"rig.lib":  "export func total() u16 { return 5 }",
		"negated":  "export func total(x u8) u8 { return -x }",
		"importer": "import lib\nexport func total() u8 { return -lib.total() }",
		"cycle":    "import cycle\nexport func total() u8 { return 5 }",
		"casts": "export func rate(x u32 hz) u32 hz {\n" +
			"    y := u32 ms(x)\n    return -x\n}",
	}
	source := func(_ context.Context, path string) (string, error) {
		raw, ok := modules[path]
		if !ok {
			return "", symbol.ErrModuleNotFound
		}
		return raw, nil
	}
	newRenames := func() *v1.Renames {
		GinkgoHelper()
		db := DeferClose(gorp.Wrap(memkv.New()))
		return MustSucceed(v1.DashRename(db, map[v1.Key]v1.TextChannel{
			1: {Name: "count", DataType: telem.Uint8T},
			2: {Name: "temp", DataType: telem.Float32T},
		}))
	}
	rewrite := func(ctx SpecContext, src v1.Source) v1.Result {
		GinkgoHelper()
		n := v1.NewStoredNegations(newRenames(), stl.NewSymbols(), source)
		return MustSucceed(n.RewriteAll(ctx, []v1.Source{src}))[0]
	}

	DescribeTable(
		"Should write the negation of an unsigned value as a subtraction",
		func(ctx SpecContext, src, expected string) {
			res := rewrite(ctx, v1.Source{Text: src, Form: v1.FormProgram})
			Expect(res).To(Equal(v1.Result{Text: expected, Parsed: true}))
		},
		Entry("a parameter", "func f(x u16) {\n    y := -x\n}",
			"func f(x u16) {\n    y := (0 - x)\n}"),
		Entry("a channel in a flow", "i64(-count) -> temp",
			"i64((0 - count)) -> temp"),
		Entry("a factor", "func f(x u8) {\n    y := -x * 2\n}",
			"func f(x u8) {\n    y := (0 - x) * 2\n}"),
		Entry("a power", "func f(x u8) {\n    y := -x ^ 2\n}",
			"func f(x u8) {\n    y := (0 - x ^ 2)\n}"),
		Entry("a term with a unit", "func f(x u32 s) {\n    y := x + -5s\n}",
			"func f(x u32 s) {\n    y := x + (0 - 5s)\n}"),
		Entry("an exponent", "func f(x u8) {\n    y := x ^ -x\n}",
			"func f(x u8) {\n    y := x ^ (0 - x)\n}"),
		Entry("a double negation", "func f(x u8) {\n    y := --x\n}",
			"func f(x u8) {\n    y := (0 - (0 - x))\n}"),
		Entry(
			"two in one line",
			"func f(x u8, xs series u8) {\n    y := -x + -xs[0]\n}",
			"func f(x u8, xs series u8) {\n    y := (0 - x) + (0 - xs[0])\n}",
		),
		Entry("a space after the operator", "func f(x u8) {\n    y := - x\n}",
			"func f(x u8) {\n    y := (0 -  x)\n}"),
		Entry("a placeholder after a wide character",
			"func f(x u8) {\n    y := f\"é° {-x} {-x}\"\n}",
			"func f(x u8) {\n    y := f\"é° {(0 - x)} {(0 - x)}\"\n}"),
	)

	DescribeTable("Should cast a literal that takes the unit of its target",
		func(ctx SpecContext, src, expected string) {
			res := rewrite(ctx, v1.Source{Text: src, Form: v1.FormProgram})
			Expect(res).To(Equal(v1.Result{Text: expected, Parsed: true}))
		},
		Entry("a declaration", "func f() {\n    y u16 s := -5000ms\n}",
			"func f() {\n    y u16 s := (0 - u16 s(5000ms))\n}"),
		Entry("a stateful variable", "func f() {\n    y u16 s $= -5000ms\n}",
			"func f() {\n    y u16 s $= (0 - u16 s(5000ms))\n}"),
		Entry("an assignment", "func f() {\n    y u16 s := 1s\n    y = -5000ms\n}",
			"func f() {\n    y u16 s := 1s\n    y = (0 - u16 s(5000ms))\n}"),
		Entry("a named output", "func f() (r u16 s) {\n    r = -5000ms\n}",
			"func f() (r u16 s) {\n    r = (0 - u16 s(5000ms))\n}"),
		Entry("one of several named outputs",
			"func f() (r u16 s, q i64) {\n    r = -5000ms\n    q = 1\n}",
			"func f() (r u16 s, q i64) {\n    r = (0 - u16 s(5000ms))\n    q = 1\n}"),
		Entry("an argument",
			"func g(a u16 s) {}\nfunc f() {\n    g(-5000ms)\n}",
			"func g(a u16 s) {}\nfunc f() {\n    g((0 - u16 s(5000ms)))\n}"),
		Entry("the elements of a series",
			"func f() {\n    y series u16 s := [-5000ms, -1000ms]\n}",
			"func f() {\n    y series u16 s := [(0 - u16 s(5000ms)), "+
				"(0 - u16 s(1000ms))]\n}"),
		Entry("a value in parentheses", "func f() {\n    y u16 s := (-(5000ms))\n}",
			"func f() {\n    y u16 s := ((0 - u16 s((5000ms))))\n}"),
		Entry("not a result, which converts after the '-'",
			"func f() u16 s {\n    return -5000ms\n}",
			"func f() u16 s {\n    return (0 - 5000ms)\n}"),
		Entry("the unit of the target", "func f() {\n    y u16 s := -5s\n}",
			"func f() {\n    y u16 s := (0 - 5s)\n}"),
	)

	DescribeTable("Should rewrite the negation of a member of a module",
		func(ctx SpecContext, imports, operand string) {
			text := "import " + imports + "\ni64(%s) -> temp"
			res := rewrite(ctx, v1.Source{
				Text: fmt.Sprintf(text, "-"+operand),
				Form: v1.FormProgram,
			})
			Expect(res.Text).To(Equal(fmt.Sprintf(text, "(0 - "+operand+")")))
		},
		Entry("a module", "lib", "lib.total()"),
		Entry("a module in a folder", "rig.lib", "lib.total()"),
		Entry("a module that the rewrite changes", "negated", "negated.total(1)"),
		Entry("a module that imports a module", "importer", "importer.total()"),
	)

	DescribeTable("Should rewrite a text that Casts also rewrites",
		func(ctx SpecContext, src, expected string) {
			renames, ambient := newRenames(), stl.NewSymbols()
			for _, w := range []v1.TextRewriter{
				v1.NewStoredCasts(renames, ambient, source),
				v1.NewStoredNegations(renames, ambient, source),
			} {
				res := MustSucceed(w.RewriteAll(ctx, []v1.Source{{
					Text: src, Form: v1.FormProgram,
				}}))
				src = res[0].Text
			}
			Expect(src).To(Equal(expected))
		},
		Entry("a negation in a cast",
			"func f(r u32 hz) i64 {\n    return i64(i64 ms(-r))\n}",
			"func f(r u32 hz) i64 {\n    return i64(i64 ms(i64((0 - r))))\n}"),
		Entry("the negation of a cast",
			"func f(r u32 hz) i64 {\n    return i64(-u32 ms(r))\n}",
			"func f(r u32 hz) i64 {\n    return i64((0 - u32 ms(u32(r))))\n}"),
		Entry("the negation of an element of a cast series",
			"func f() u64 {\n    raw series i64 := [3, 4]\n"+
				"    return -series u64(raw)[0]\n}",
			"func f() u64 {\n    raw series i64 := [3, 4]\n"+
				"    return (0 - u64(raw[0]))\n}"),
		Entry("a member of a module that needs both",
			"import casts\nfunc f(r u32 hz) i64 {\n"+
				"    return i64(i64 ms(-casts.rate(r)))\n}",
			"import casts\nfunc f(r u32 hz) i64 {\n"+
				"    return i64(i64 ms(i64((0 - casts.rate(r)))))\n}"),
	)

	DescribeTable("Should keep the negation of a member of unknown type",
		func(ctx SpecContext, text string) {
			res := rewrite(ctx, v1.Source{Text: text, Form: v1.FormProgram})
			Expect(res).To(Equal(v1.Result{Text: text, Parsed: true}))
		},
		Entry("no module", "import other\ni64(-other.total()) -> temp"),
		Entry("a cycle of imports", "import cycle\ni64(-cycle.total()) -> temp"),
	)

	DescribeTable("Should keep another text",
		func(ctx SpecContext, src string) {
			res := rewrite(ctx, v1.Source{Text: src, Form: v1.FormProgram})
			Expect(res).To(Equal(v1.Result{Text: src, Parsed: true}))
		},
		Entry("a signed value", "func f(x i8) {\n    y := -x\n}"),
		Entry("a float channel", "-temp -> temp"),
		Entry("a cast to a signed type", "func f(x u8) {\n    y := -i16(x)\n}"),
		Entry("a series, which never compiled",
			"func f(x series u8) {\n    y := -x\n}"),
		Entry("a cast of a literal", "func f() {\n    y := u8(-5)\n}"),
	)

	It("Should rewrite a calculation, whose first line moves", func(ctx SpecContext) {
		res := rewrite(ctx, v1.Source{
			Text: "return -count +\n  -count",
			Form: v1.FormCalculation,
		})
		Expect(res.Text).To(Equal("return (0 - count) +\n  (0 - count)"))
	})

	It("Should rewrite the body of a graph function", func(ctx SpecContext) {
		res := rewrite(ctx, v1.Source{
			Text:     "{ return -x }",
			Form:     v1.FormBody,
			Function: "f",
			Inputs:   types.Params{{Name: "x", Type: types.U32()}},
			Outputs:  types.Params{{Name: "output", Type: types.U32()}},
		})
		Expect(res.Text).To(Equal("{ return (0 - x) }"))
	})

	It("Should keep a text that does not parse", func(ctx SpecContext) {
		res := rewrite(ctx, v1.Source{Text: "x := := -count", Form: v1.FormProgram})
		Expect(res).To(Equal(v1.Result{Text: "x := := -count"}))
	})
})
