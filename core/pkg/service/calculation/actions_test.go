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
	set := func(expression string) calculation.Action {
		return calculation.NewSetExpressionAction(
			calculation.SetExpressionPayload{Expression: expression},
		)
	}

	It("Should set the expression", func() {
		Expect(calculation.Reduce(c, set("return 4"))).
			To(HaveField("Expression", "return 4"))
	})

	It("Should keep the expression of the last action of a dispatch", func() {
		Expect(calculation.Reduce(c, set("return 4"), set("return 5"))).
			To(HaveField("Expression", "return 5"))
	})
})
