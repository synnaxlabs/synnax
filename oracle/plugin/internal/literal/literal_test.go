// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package literal_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/internal/literal"
)

var _ = Describe("Float", func() {
	DescribeTable("Should render a literal that reads back exactly",
		func(v float64, expected string) {
			Expect(literal.Float(v)).To(Equal(expected))
		},
		Entry("a short fraction", 0.5, "0.500000"),
		Entry("zero", 0.0, "0.000000"),
		Entry("a negative", -2.25, "-2.250000"),
		Entry("a small value", 1e-7, "1e-07"),
		Entry("a long fraction", 0.1234567, "0.1234567"),
	)
})

var _ = Describe("CppString", func() {
	DescribeTable("Should render a C++ literal that holds the string",
		func(s, expected string) {
			Expect(literal.CppString(s)).To(Equal(expected))
		},
		Entry("plain text", "task", `"task"`),
		Entry("named escapes", "a\tb\"c\\d", `"a\tb\"c\\d"`),
		Entry("a hex escape before a hex digit", "\x01F", `"\x01""F"`),
		Entry("a hex escape before other text", "\x01z", `"\x01z"`),
		Entry("a hex escape at the end", "a\x01", `"a\x01"`),
		Entry("two hex escapes in a row", "\x01\x02", `"\x01\x02"`),
		Entry("an escaped backslash before an x", "\\x01F", `"\\x01F"`),
		Entry("a unicode escape", "\u0085F", `"\u0085F"`),
	)
})

var _ = Describe("TSString", func() {
	DescribeTable("Should render a TypeScript literal that holds the string",
		func(s, expected string) {
			Expect(literal.TSString(s)).To(Equal(expected))
		},
		Entry("plain text", "task", `"task"`),
		Entry("named escapes", "a\tb\"c\\d", `"a\tb\"c\\d"`),
		Entry("printable text outside ASCII", "Ω·m²", `"Ω·m²"`),
		Entry("a character above the basic plane", "\U0001F600", `"\uD83D\uDE00"`),
	)
})
