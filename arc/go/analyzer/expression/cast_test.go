// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package expression_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/analyzer"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/parser"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Casts", func() {
	It("Should return each cast with its types, in order", func(bCtx SpecContext) {
		ast := MustSucceed(parser.Parse(`func f() {
    xs := [1s, 2s]
    y := i64 ms(i32(xs[0])) + 5ms
    zs := series i64 hz(xs)
    a := i64 blob(y)
}`))
		ctx := acontext.NewRoot(bCtx, ast, buildExpressionRoot(nil))
		analyzer.AnalyzeProgram(ctx)
		found := lo.Map(expression.Casts(ctx), func(c expression.Cast, _ int) string {
			return c.Source.String() + " to " + c.Target.String()
		})
		Expect(found).To(Equal([]string{
			"i32 to i64 ms",
			"i64 s to i32",
			"series i64 s to series i64 hz",
		}))
	})
})
