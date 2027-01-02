// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package parser_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/parser"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("LoneValues", func() {
	It("Should give each lone value of a tree", func() {
		program := MustSucceed(
			parser.Parse("func f() {\nx * 2\ng()\nif x {\ny\n}\nz = 1\n}"),
		)
		Expect(lo.Map(
			parser.LoneValues(program),
			func(e parser.IExpressionContext, _ int) string { return e.GetText() },
		)).To(Equal([]string{"x*2", "y"}))
	})
})
