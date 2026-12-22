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
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Check: the subtractions of a Core with default names", func() {
	// Only a subtraction compiles in each of these texts on v0.62.
	DescribeTable("Should keep the text",
		func(ctx SpecContext, src string, channels ...string) {
			db := DeferClose(gorp.Wrap(memkv.New()))
			byKey := make(map[v1.Key]v1.TextChannel, len(channels))
			for i, name := range channels {
				byKey[v1.Key(i+1)] = v1.TextChannel{
					Name: name, DataType: telem.Float64T,
				}
			}
			srcs := []v1.Source{{Text: src, Form: v1.FormProgram}}
			d := MustSucceed(v1.NewDashes(
				ctx, MustSucceed(v1.DashRename(db, byKey)), stl.NewSymbols(), srcs,
			))
			Expect(MustSucceed(d.RewriteAll(ctx, srcs))[0].Text).To(Equal(src))
		},
		Entry("a member less a cast of a channel",
			"import lib\nx := lib.limit-f64(a)", "a"),
		Entry("a member less a cast of a parameter",
			"import lib\nfunc f(n f32) i64 {\n    return lib.limit-i64(n)\n}"),
		Entry("a constant less a cast",
			"import math\nfunc f(n f32) f64 {\n    return math.pi-f64(n)\n}"),
		Entry("a member less a parameter",
			"import lib\nfunc f(n i64) i64 {\n    return lib.limit-n\n}"),
		Entry("a member less a call",
			"import lib\nfunc f(s series f64) i64 {\n    return lib.limit-len(s)\n}"),
		Entry("a member less a member of a module",
			"import lib\nx := lib.limit-lib.step"),
		Entry("a member less a number with an exponent",
			"import lib\nx := lib.limit-1e3"),
		Entry("a channel less a cast", "x := a-f64(b)", "a", "b"),
		Entry("a channel less a cast, beside a name that a channel holds",
			"x := a-b + a-f64(b)", "a", "b", "a-b"),
		Entry("a variable less a cast in a format string",
			"import lib\nx := 1\ns := f\"{lib.limit-i64(x)}\""),
	)
})
