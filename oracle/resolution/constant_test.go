// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resolution_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/resolution"
)

var _ = Describe("Constant", func() {
	DescribeTable("OutputPath",
		func(expressions resolution.Expressions, expected string) {
			constant := resolution.Constant{
				Domains: map[string]resolution.Domain{
					"go": {Name: "go", Expressions: expressions},
				},
			}
			Expect(constant.OutputPath("go")).To(Equal(expected))
			Expect(constant.OutputPath("ts")).To(BeEmpty())
		},
		Entry(
			"Should return the path of the output",
			resolution.Expressions{{
				Name:   "output",
				Values: []resolution.ExpressionValue{{StringValue: "x/go/unit"}},
			}},
			"x/go/unit",
		),
		Entry(
			"Should return no path when the language omits the constant",
			resolution.Expressions{
				{
					Name:   "output",
					Values: []resolution.ExpressionValue{{StringValue: "x/go/unit"}},
				},
				{Name: "omit"},
			},
			"",
		),
		Entry("Should return no path without an output", resolution.Expressions{}, ""),
		Entry(
			"Should return no path for an output without a value",
			resolution.Expressions{{Name: "output"}},
			"",
		),
	)
})
