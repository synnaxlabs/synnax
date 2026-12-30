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
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ChannelKeys", func() {
	rewrite := func(ctx SpecContext, form v1.Form, src string) string {
		GinkgoHelper()
		w := v1.ChannelKeys{
			Paths: map[v1.Key]string{
				100: "in", 200: "rig.out", 300: "Stand A.pt", 400: "f",
			},
			Ambient: stl.NewSymbols(),
		}
		results := MustSucceed(w.RewriteAll(ctx, []v1.Source{{Text: src, Form: form}}))
		Expect(results).To(HaveLen(1))
		return results[0].Text
	}
	const (
		decl   = "func f(c chan f64) { out = c + 7.0 }\n"
		unused = "func g(c chan f64) { out = 7.0 }\n"
	)

	DescribeTable("Should write the path of a channel in place of its key",
		func(ctx SpecContext, src, want string) {
			Expect(rewrite(ctx, v1.FormProgram, src)).To(Equal(want))
		},
		Entry("by name", decl+"go -> f(c=100)", decl+"go -> f(c=in)"),
		Entry("in a folder", decl+"go -> f(c=200)", decl+"go -> f(c=rig.out)"),
		Entry("with a path that needs quotes",
			decl+"go -> f(c=300)", decl+"go -> f(c='Stand A.pt')"),
		Entry("with a name that the text declares",
			decl+"go -> f(c=400)", decl+"go -> f(c='f')"),
		Entry("after text that is not ASCII",
			"// 50 °C\n"+decl+"go -> f(c=100)", "// 50 °C\n"+decl+"go -> f(c=in)"),
		Entry("in a stage",
			decl+"main := sequence {\n    stage a {\n        go -> f(c=100)\n    }\n}",
			decl+"main := sequence {\n    stage a {\n        go -> f(c=in)\n    }\n}"),
		Entry("beside a value",
			"func g(a i64, c chan f64) { out = c + f64(a) }\ngo -> g(a=100, c=100)",
			"func g(a i64, c chan f64) { out = c + f64(a) }\ngo -> g(a=100, c=in)"),
		Entry("beside a function that gives the name of a channel",
			decl+"func h() { f(in) }\ngo -> h()\ngo -> f(c=100)",
			decl+"func h() { f(in) }\ngo -> h()\ngo -> f(c=in)"),
		Entry("by position, for a parameter with no use",
			unused+"go -> g(100)", unused+"go -> g(in)"),
		Entry("in a function, for a parameter with no use",
			unused+"func h() { g(100) }\ngo -> h()",
			unused+"func h() { g(in) }\ngo -> h()"),
	)

	DescribeTable("Should keep the text",
		func(ctx SpecContext, form v1.Form, src string) {
			Expect(rewrite(ctx, form, src)).To(Equal(src))
		},
		Entry("a key with no channel", v1.FormProgram, decl+"go -> f(c=101)"),
		Entry("a float", v1.FormProgram, decl+"go -> f(c=100.0)"),
		Entry("a value parameter", v1.FormProgram,
			"func g(a i64) { out = f64(a) }\ngo -> g(100)"),
		Entry("a flow that gives a used parameter by position", v1.FormProgram,
			decl+"go -> f(100)"),
		Entry("a program that gives another used parameter by position", v1.FormProgram,
			decl+"go -> f(in)\ngo -> f(c=100)"),
		Entry("a program that gives a key in a function", v1.FormProgram,
			decl+"func h() { f(100) }\ngo -> h()\ngo -> f(c=100)"),
		Entry("a built-in function", v1.FormProgram,
			"go -> set_authority(value=100, channel=100)"),
		Entry("a function that reads the parameter", v1.FormProgram,
			decl+"func h() { f(100) }\ngo -> h()"),
		Entry("a function that writes the parameter", v1.FormProgram,
			"func g(c chan f64) { c = 5.0 }\nfunc h() { g(100) }\ngo -> h()"),
		Entry("a function that passes on the parameter", v1.FormProgram,
			"func k(c chan f64) { c = 5.0 }\nfunc g(c chan f64) { k(c) }\n"+
				"func h() { g(100) }\ngo -> h()"),
		Entry("an unknown function", v1.FormProgram, "go -> missing(c=100)"),
		Entry("a text that does not parse", v1.FormProgram, decl+"go -> f(c=100"),
		Entry("the body of a graph function", v1.FormBody, "{ f(100) }"),
	)
})
