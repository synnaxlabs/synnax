// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package analyzer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/domain/doc"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
)

// unitSchema declares the types that the constants of the specs hold.
const unitSchema = `
@go output "x/go/unit"
@ts output "x/ts/src/unit"

Kind enum {
	pressure = "pressure"
	mass     = "mass"
}

Unit struct {
	symbol  string
	kind    Kind
	factor  float64
	offset  float64  = 0.0
	aliases string[] = []
}
`

var _ = Describe("Constants", func() {
	var loader *MockFileLoader

	BeforeEach(func() { loader = NewMockFileLoader() })

	Describe("Values", func() {
		It("Should keep the type, the values, and the doc", func() {
			table, diag := Analyze(unitSchema+`
Units const Unit[] = [
	{ symbol = "psi", kind = pressure, factor = 6894.757293168362 },
	{ symbol = "kg", kind = mass, factor = 1.0, aliases = ["kilogram"] }
] {
	@doc value "holds each unit."
}
`, "unit", loader)
			Expect(diag).To(HaveNoDiagnostics())
			Expect(table.Constants).To(HaveLen(1))
			units := table.Constants[0]
			Expect(units.Name).To(Equal("Units"))
			Expect(units.QualifiedName).To(Equal("unit.Units"))
			Expect(units.OutputPath("go")).To(Equal("x/go/unit"))
			Expect(units.OutputPath("ts")).To(Equal("x/ts/src/unit"))
			Expect(units.OutputPath("py")).To(BeEmpty())
			Expect(doc.Get(units.Domains)).To(Equal("holds each unit."))
			Expect(units.Value.Elements).To(HaveLen(2))
		})

		It(
			"Should write each field in the order of the struct, defaults included",
			func() {
				table, diag := Analyze(unitSchema+`
Units const Unit[] = [{ factor = 1.0, kind = mass, symbol = "kg" }]
`, "unit", loader)
				Expect(diag).To(HaveNoDiagnostics())
				value := table.Constants[0].Value.Elements[0]
				Expect(value.Fields).To(HaveLen(5))
				Expect(value.Fields[0]).To(Equal(resolution.StructFieldValue{
					Name: "symbol",
					Value: resolution.ExpressionValue{
						Kind: resolution.ValueKindString, StringValue: "kg",
					},
				}))
				Expect(value.Fields[1].Name).To(Equal("kind"))
				Expect(value.Fields[2].Name).To(Equal("factor"))
				Expect(value.Fields[3]).To(Equal(resolution.StructFieldValue{
					Name: "offset",
					Value: resolution.ExpressionValue{
						Kind: resolution.ValueKindFloat,
					},
				}))
				Expect(value.Fields[4].Name).To(Equal("aliases"))
				Expect(value.Fields[4].Value.Kind).
					To(Equal(resolution.ValueKindArray))
			},
		)
	})

	DescribeTable(
		"Should reject a constant that no language can hold",
		func(source, message string) {
			_, diag := Analyze(unitSchema+source, "unit", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(message))
		},
		Entry(
			"another keyword",
			`Units list Unit[] = []`,
			`Units: expected 'const' before the type, got "list"`,
		),
		Entry(
			"a type that is not a list",
			`Units const Unit = []`,
			`constant "Units" must be a list of any length, such as Unit[]`,
		),
		Entry(
			"a list of a fixed length",
			`Names const string[2] = ["a"]`,
			`constant "Names" must be a list of any length, such as Unit[]`,
		),
		Entry(
			"a type that does not exist",
			`Units const Volume[] = []`,
			`unresolved type: Volume`,
		),
		Entry(
			"the name of a type",
			`Kind const string[] = ["a"]`,
			`duplicate definition: unit.Kind`,
		),
		Entry(
			"the name of another constant",
			"Names const string[] = [\"a\"]\nNames const string[] = [\"b\"]",
			`duplicate definition: unit.Names`,
		),
		Entry(
			"a missing required field",
			`Units const Unit[] = [
	{ symbol = "psi", kind = pressure, factor = 1.0 },
	{ symbol = "kg", kind = mass }
]`,
			`value 2 of constant "Units" leaves out "factor", which Unit requires`,
		),
		Entry(
			"an empty value of a struct that has a required field",
			`Units const Unit[] = [{}]`,
			`constant "Units" leaves out "symbol", which Unit requires`,
		),
		Entry(
			"a field that the struct does not have",
			`Units const Unit[] = [
	{ symbol = "kg", kind = mass, factor = 1.0, ratio = 2.0 }
]`,
			`constant "Units" sets "ratio", which Unit does not declare`,
		),
		Entry(
			"a member that the enum does not have",
			`Units const Unit[] = [{ symbol = "kg", kind = weight, factor = 1.0 }]`,
			`constant "Units" has the name weight for "kind", whose type is Kind`,
		),
		Entry(
			"a value of another type",
			`Units const Unit[] = [{ symbol = 4, kind = mass, factor = 1.0 }]`,
			`constant "Units" has the number 4 for "symbol", whose type is string`,
		),
		Entry(
			"a number above the range of its type",
			`Counts const uint8[] = [255, 256]`,
			`value 2 of constant "Counts" has the number 256 for "Counts", whose type is uint8`,
		),
		Entry(
			"a number below the range of its type",
			`Counts const int8[] = [-128, -129]`,
			`constant "Counts" has the number -129 for "Counts", whose type is int8`,
		),
		Entry(
			"a negative number for a type that has none",
			`Counts const uint32[] = [-1]`,
			`constant "Counts" has the number -1 for "Counts", whose type is uint32`,
		),
		Entry(
			"a type that a language of the constant omits",
			"Label struct {\n\ttext string\n\n\t@ts omit\n}\n"+
				`Labels const Label[] = []`,
			`unit.Labels generates for ts but its type references unit.Label, which `+
				`is omitted in ts`,
		),
		Entry(
			"a 64-bit integer",
			`Counts const int64[] = [1]`,
			`constant "Counts" cannot hold int64`,
		),
		Entry(
			"a uint12",
			`Codes const uint12[] = [1]`,
			`constant "Codes" cannot hold uint12`,
		),
		Entry(
			"a struct with a uint20",
			"Label struct {\n\tcode uint20\n}\nLabels const Label[] = []",
			`constant "Labels" cannot hold uint20`,
		),
		Entry(
			"a map",
			"Table struct {\n\tnames map<string, string>\n}\n"+
				`Tables const Table[] = []`,
			`constant "Tables" cannot hold`,
		),
		Entry(
			"a struct with an optional field",
			"Label struct {\n\ttext string?\n}\n"+
				`Labels const Label[] = []`,
			`constant "Labels" cannot hold unit.Label, whose field "text" is optional`,
		),
		Entry(
			"a struct with extends",
			"Gauge struct extends Unit {\n\tzero float64\n}\n"+
				`Gauges const Gauge[] = []`,
			`cannot hold unit.Gauge, a struct with extends or type parameters`,
		),
		Entry(
			"an integer enum",
			"Level enum {\n\tlow = 1\n\thigh = 2\n}\n"+
				`Levels const Level[] = [low]`,
			`cannot hold unit.Level, an integer enum`,
		),
	)

	It("Should keep an output alive that only a constant uses", func() {
		_, diag := Analyze(`
@go output "x/go/names"
@ts output "x/ts/src/names"

Kind enum {
	mass = "mass"

	@ts omit
}

Names const string[] = ["a"]
`, "names", loader)
		Expect(diag).To(HaveNoDiagnostics())
	})

	DescribeTable(
		"Should reject a type that another file declares",
		func(name string) {
			loader.Add("schemas/x/unit", unitSchema+"\nCode uint32\n")
			_, diag := Analyze(`
import "schemas/x/unit"

@go output "x/go/pressure"

Values const unit.`+name+`[] = []
`, "pressure", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				`constant "Values" cannot hold unit.` + name +
					`, which another file declares`,
			))
		},
		Entry("a struct", "Unit"),
		Entry("an enum", "Kind"),
		Entry("a named number", "Code"),
	)

	DescribeTable(
		"Should reject an output in a language with no generator of constants",
		func(lang string) {
			source := "@" + lang + ` output "x/` + lang + `/names"

Names const string[] = ["a"]
`
			_, diag := Analyze(source, "names", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				`constant "Names" has a @` + lang + ` output`,
			))

			_, diag = Analyze(`
@`+lang+` output "x/`+lang+`/names"

Kind enum {
	mass = "mass"
}

Names const string[] = ["a"] {
	@`+lang+` omit
}
`, "names", loader)
			Expect(diag).To(HaveNoDiagnostics())
		},
		Entry("Python", "py"),
		Entry("C++", "cpp"),
	)
})
