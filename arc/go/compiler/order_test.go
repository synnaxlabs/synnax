// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package compiler_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/compiler"
	. "github.com/synnaxlabs/arc/symbol/testutil"
	"github.com/synnaxlabs/arc/text"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/tetratelabs/wazero"
)

var _ = Describe("Order of two units", func() {
	var r wazero.Runtime
	BeforeEach(func(ctx SpecContext) { r = wazero.NewRuntime(ctx) })
	AfterEach(func(ctx SpecContext) { Expect(r.Close(ctx)).To(Succeed()) })

	DescribeTable("should order two 64-bit integers that do not fit in one unit",
		func(
			ctx SpecContext,
			kind, left, leftUnit, right, rightUnit string,
			order int,
		) {
			prog := MustSucceed(text.Parse(text.Text{Raw: fmt.Sprintf(`
			func test() i64 {
				a %[1]s %[3]s := %[2]s
				b %[1]s %[5]s := %[4]s
				if a > b {
					return 1
				}
				if a < b {
					return -1
				}
				return 0
			}`, kind, left, leftUnit, right, rightUnit)}))
			inter, diag := text.Analyze(ctx, prog, NewRoot(nil))
			Expect(diag.Ok()).To(BeTrue(), diag.String())
			output := MustSucceed(compiler.Compile(ctx, inter))
			mod := MustSucceed(r.Instantiate(ctx, output.WASM))
			results := MustSucceed(mod.ExportedFunction("test").Call(ctx))
			Expect(int64(results[0])).To(Equal(int64(order)))
		},
		Entry(nil, "i64", "9223372036854775807", "s", "0", "ms", 1),
		Entry(nil, "i64", "-9223372036854775808", "s", "0", "ms", -1),
		Entry(nil, "i64", "3", "s", "3000", "ms", 0),
		Entry(nil, "i64", "0", "ms", "9223372036854775807", "s", -1),
		Entry(nil, "i64", "0", "ms", "-9223372036854775808", "s", 1),
		Entry(nil, "i64", "9223372036854775807", "psi", "0", "Pa", 1),
		Entry(nil, "i64", "-9223372036854775808", "psi", "0", "Pa", -1),
		Entry(nil, "i64", "0", "Pa", "9223372036854775807", "psi", -1),
		Entry(nil, "u64", "18446744073709551615", "s", "0", "ms", 1),
		Entry(nil, "u64", "384", "ms", "18446744073709552", "s", -1),
		Entry(nil, "u64", "18446744073709551615", "psi", "0", "Pa", 1),
		Entry(nil, "u64", "34474", "Pa", "5", "psi", 1),
	)
})
