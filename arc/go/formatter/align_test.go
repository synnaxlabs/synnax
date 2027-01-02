// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package formatter_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/formatter"
)

// lines joins the lines of a program, so a spec shows each line at its column.
func lines(l ...string) string { return strings.Join(l, "\n") }

var _ = Describe("Alignment", func() {
	DescribeTable("Should align",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected + "\n"))
			Expect(formatter.Format(expected + "\n")).To(Equal(expected + "\n"))
		},
		Entry("the types of the fields of a struct declaration",
			lines(
				"struct tank {",
				"    pt chan f32,",
				"    limit f32,",
				"}",
			),
			lines(
				"struct tank {",
				"    pt    chan f32,",
				"    limit f32,",
				"}",
			),
		),
		Entry("the type of a field that is a struct",
			lines(
				"struct site {",
				"    main lib.tank,",
				"    limit f32,",
				"}",
			),
			lines(
				"struct site {",
				"    main  lib.tank,",
				"    limit f32,",
				"}",
			),
		),
		Entry("the equal signs of a struct value on several lines",
			lines(
				"tank_a := tank{",
				"    pt = a_pt,",
				"    limit = 300,",
				"}",
			),
			lines(
				"tank_a := tank{",
				"    pt    = a_pt,",
				"    limit = 300,",
				"}",
			),
		),
		Entry("the comments at the end of the lines of fields",
			lines(
				"tank_a := tank{",
				"    pt = a_pt, // the pressure",
				"    limit = 300, // the limit",
				"    vlv = a_vlv,",
				"}",
			),
			lines(
				"tank_a := tank{",
				"    pt    = a_pt, // the pressure",
				"    limit = 300,  // the limit",
				"    vlv   = a_vlv,",
				"}",
			),
		),
		Entry("the comments of the fields of a struct declaration",
			lines(
				"struct tank {",
				"    pt chan f32, // the pressure",
				"    limit f32 psi // the limit",
				"}",
			),
			lines(
				"struct tank {",
				"    pt    chan f32, // the pressure",
				"    limit f32 psi,  // the limit",
				"}",
			),
		),
		Entry("consecutive declarations",
			lines(
				"a_run := fill(tank_a)",
				"second_run := fill(tank_b)",
				"count i64 $= 0",
			),
			lines(
				"a_run      := fill(tank_a)",
				"second_run := fill(tank_b)",
				"count i64  $= 0",
			),
		),
		Entry("consecutive exported declarations",
			lines("export a := 1", "export total := 2"),
			lines("export a     := 1", "export total := 2"),
		),
		Entry("an exported declaration and a declaration with no export",
			lines("export a := 1", "total := 2"),
			lines("export a := 1", "total    := 2"),
		),
		Entry("the declarations of a function and not the block below them",
			lines(
				"func f() {",
				"    a := 1",
				"    total := 2",
				"    if a > 0 {",
				"        c := 3",
				"    }",
				"}",
			),
			lines(
				"func f() {",
				"    a     := 1",
				"    total := 2",
				"    if a > 0 {",
				"        c := 3",
				"    }",
				"}",
			),
		),
	)

	DescribeTable("Should end a group at",
		func(input string) {
			Expect(formatter.Format(input)).To(Equal(input + "\n"))
		},
		Entry("a blank line", lines("a := 1", "", "total := 2")),
		Entry("a comment line", lines("a := 1", "// the total", "total := 2")),
		Entry("a declaration on several lines", lines(
			"a := 1",
			"tank_a := tank{",
			"    pt = a_pt,",
			"}",
			"total := 2",
		)),
		Entry("a line that is not a declaration", lines(
			"a := 1", "a -> out", "total := 2",
		)),
		Entry("a blank line between the fields of a struct", lines(
			"struct tank {", "    pt chan f32,", "", "    limit f32,", "}",
		)),
		Entry("a blank line between the fields of a struct value", lines(
			"tank_a := tank{", "    pt = a_pt,", "", "    limit = 300,", "}",
		)),
	)

	It("Should not change a struct value on one line", func() {
		input := "tank_a := tank{pt = a_pt, limit = 300}"
		Expect(formatter.Format(input)).To(Equal(input + "\n"))
	})

	It("Should not change content that does not parse", func() {
		input := lines("a := := 1", "total := 2")
		Expect(formatter.Format(input)).To(Equal(input + "\n"))
	})
})

var _ = Describe("Struct formatting", func() {
	DescribeTable("Should format",
		func(input, expected string) {
			Expect(formatter.Format(input)).To(Equal(expected + "\n"))
			Expect(formatter.Format(expected + "\n")).To(Equal(expected + "\n"))
		},
		Entry("a declaration that fits on its line",
			"export struct tank {pt chan f32, limit   f32 psi,vlv chan bool , }",
			"export struct tank {pt chan f32, limit f32 psi, vlv chan bool}",
		),
		Entry("a declaration on several lines",
			lines(
				"export struct tank {pt chan f32,",
				"  limit   f32 psi, vlv chan bool}",
			),
			lines(
				"export struct tank {",
				"    pt    chan f32,",
				"    limit f32 psi,",
				"    vlv   chan bool,",
				"}",
			),
		),
		Entry("a declaration that is longer than a line",
			"struct tank {a_long_pressure_channel chan f32, a_long_valve_channel chan "+
				"bool, limit f32}",
			lines(
				"struct tank {",
				"    a_long_pressure_channel chan f32,",
				"    a_long_valve_channel    chan bool,",
				"    limit                   f32,",
				"}",
			),
		),
		Entry("a value that fits on its line",
			"tank_a   :=   tank{ pt=a_pt , limit = 300, }",
			"tank_a := tank{pt = a_pt, limit = 300}",
		),
		Entry("a value of a struct of a module",
			"tank_a   := lib.tank{pt=a_pt}",
			"tank_a := lib.tank{pt = a_pt}",
		),
		Entry("a value with a space before its brace, which stays",
			"tank_a := tank  {pt=a_pt}",
			"tank_a := tank {pt = a_pt}",
		),
		Entry("a value on several lines",
			lines(
				"tank_a := tank{pt = a_pt, // the pressure",
				"  limit = 300}",
			),
			lines(
				"tank_a := tank{",
				"    pt    = a_pt, // the pressure",
				"    limit = 300,",
				"}",
			),
		),
		Entry("a value that is longer than a line",
			"tank_a := tank{pt = a_long_pressure_channel, vlv = a_long_valve_channel, "+
				"limit = 300000000}",
			lines(
				"tank_a := tank{",
				"    pt    = a_long_pressure_channel,",
				"    vlv   = a_long_valve_channel,",
				"    limit = 300000000,",
				"}",
			),
		),
		Entry("an empty value on two lines, with no indent on the line after it",
			lines("tank_a := tank{", "}", "x := 1"),
			lines("tank_a := tank{", "}", "x := 1"),
		),
		Entry("a value as an argument",
			"a_run := fill(tank{pt=a_pt,limit=300}, 5)",
			"a_run := fill(tank{pt = a_pt, limit = 300}, 5)",
		),
		Entry(
			"a struct parameter",
			lines(
				"sequence fill(t   tank, u lib.tank) {",
				"stage open {",
				"true -> t.vlv",
				"}",
				"}",
			),
			lines(
				"sequence fill(t tank, u lib.tank) {",
				"    stage open {",
				"        true -> t.vlv",
				"    }",
				"}",
			),
		),
		Entry(
			"a struct as a return type",
			lines("func f()   lib.tank{", "return 1", "}"),
			lines("func f() lib.tank {", "    return 1", "}"),
		),
		Entry(
			"a named output with no parentheses",
			lines("func f()result f32{", "result = 1", "}"),
			lines("func f() result f32 {", "    result = 1", "}"),
		),
	)
})
