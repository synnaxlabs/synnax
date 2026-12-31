// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package op_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/stl/op"
	"github.com/synnaxlabs/arc/types"
)

var _ = Describe("Declared comparisons", func() {
	DescribeTable("IsComparison",
		func(name string, want bool) { Expect(op.IsComparison(name)).To(Equal(want)) },
		Entry("a comparison", "ge", true),
		Entry("a logical operator", "and", false),
		Entry("another name", "gt_f64", false),
	)

	It("Should leave the unit out of the name of a declaration", func() {
		Expect(op.DeclarationName("gt", types.F32())).To(Equal("gt_f32"))
		Expect(op.DeclarationName("gt", types.TimeStamp())).To(Equal("gt_i64"))
	})

	It("Should declare a function that compares its trigger with b", func() {
		Expect(op.Declaration("le", "low", types.F64())).
			To(Equal("func low(b f64) {a f64} bool {\n\treturn a <= b\n}"))
	})
})
