// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
)

var _ = Describe("SetExpression", func() {
	var c calculation.Calculation
	BeforeEach(func() {
		c = calculation.Calculation{Key: uuid.New(), Expression: "return 2"}
	})
	set := func(expression string, base *string) calculation.Action {
		return calculation.NewSetExpressionAction(
			calculation.SetExpressionPayload{Expression: expression, Base: base},
		)
	}

	It("Should set the expression when the payload has no base", func() {
		Expect(calculation.Reduce(c, set("return 4", nil))).
			To(HaveField("Expression", "return 4"))
	})

	It("Should set the expression when the base is the expression", func() {
		Expect(calculation.Reduce(c, set("return 4", new("return 2")))).
			To(HaveField("Expression", "return 4"))
	})

	DescribeTable("Should refuse a base that differs from the expression, with the "+
		"expression", func(base string) {
		Expect(calculation.Reduce(c, set("return 4", &base))).Error().To(MatchError(
			calculation.ExpressionChangedError{Key: c.Key, Expression: "return 2"},
		))
	},
		Entry("an older expression", "return 1"),
		Entry("the expression with other spacing", "return  2"),
		Entry("an empty base", ""),
	)

	It("Should accept a stale base when the expression is the stored one", func() {
		Expect(calculation.Reduce(c, set("return 2", new("return 1")))).
			To(Equal(c))
	})

	It("Should compare a base with the expression that an earlier action set", func() {
		Expect(calculation.Reduce(
			c,
			set("return 4", new("return 2")),
			set("return 5", new("return 4")),
		)).To(HaveField("Expression", "return 5"))
	})
})

var _ = Describe("ExpressionChangedError", func() {
	It("Should say that the expression changed", func() {
		Expect(calculation.ExpressionChangedError{}).To(
			MatchError("the expression changed after the edit started"),
		)
	})
})
