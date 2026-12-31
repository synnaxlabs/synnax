// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/expression"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ReportConversion", func() {
	// report returns the messages for source, of type from, that converts to to.
	report := func(
		ctx SpecContext, source string, from, to types.Type, opts ...symbol.RootOption,
	) []string {
		GinkgoHelper()
		aCtx := context.NewRoot(
			ctx,
			MustSucceed(parser.ParseExpression(source)),
			symbol.NewRoot(nil, nil, opts...),
		)
		expression.ReportConversion(aCtx, aCtx.AST, from, to)
		messages := make([]string, 0, len(*aCtx.Diagnostics))
		for _, d := range *aCtx.Diagnostics {
			Expect(d.Code).To(Equal(codes.UnitConverted.Code))
			messages = append(messages, d.Message)
		}
		return messages
	}
	psi, bar := units.In(types.F64(), "psi"), units.In(types.F64(), "bar")

	DescribeTable("Should report a value that converts",
		func(ctx SpecContext, source, message string) {
			Expect(report(ctx, source, psi, bar, symbol.WithConversionsReported())).
				To(ConsistOf("unit converted: " + message))
		},
		Entry("a literal", "50psi", "50psi is 3.44738 bar"),
		Entry("a negative literal", "-50psi", "-50psi is -3.44738 bar"),
		Entry("a name", "p", "p converts from psi to bar"),
	)

	DescribeTable("Should report nothing",
		func(ctx SpecContext, from, to types.Type, opts ...symbol.RootOption) {
			Expect(report(ctx, "50psi", from, to, opts...)).To(BeEmpty())
		},
		Entry("when the root does not ask for it", psi, bar),
		Entry("for one unit", psi, psi, symbol.WithConversionsReported()),
		Entry("for a target with no unit",
			psi, types.F64(), symbol.WithConversionsReported()),
		Entry("for a unit that does not convert",
			psi, units.In(types.F64(), "K"), symbol.WithConversionsReported()),
	)
})
