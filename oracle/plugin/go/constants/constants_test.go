// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package constants_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/go/constants"
	. "github.com/synnaxlabs/oracle/testutil"
)

const file = "constants.gen.go"

var _ = Describe("Go Constants Plugin", func() {
	var (
		loader *MockFileLoader
		p      *constants.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = constants.New(constants.DefaultOptions())
	})

	It("Should have the name, domains, and requirements of a Go plugin", func() {
		Expect(p.Name()).To(Equal("go/constants"))
		Expect(p.Domains()).To(Equal([]string{"go"}))
		Expect(p.Requires()).To(Equal([]string{"go/types"}))
	})

	It("Should emit no files when no schema declares a constant", func() {
		resp := MustGenerate(`
			@go output "x/go/unit"

			Unit struct {
				symbol string
			}
		`, "unit", loader, p)
		Expect(resp.Files).To(BeEmpty())
	})

	It("Should return a new list of structs without their zero fields", func() {
		resp := MustGenerate(`
			@go output "x/go/unit"

			Kind enum {
				pressure    = "pressure"
				temperature = "temperature"
			}

			Unit struct {
				symbol  string
				kind    Kind
				factor  float64
				offset  float64  = 0.0
				aliases string[] = []
			}

			Units const Unit[] = [
				{
					symbol = "psi",
					kind = pressure,
					factor = 6894.757293168362,
					aliases = ["lbf/in²", "lb/in²"]
				},
				{ symbol = "°C", kind = temperature, factor = 1.0, offset = 273.15 }
			] {
				@doc value "holds each unit."
			}
		`, "unit", loader, p)
		Expect(resp.Files).To(HaveLen(1))
		Expect(resp.Files[0].Path).To(Equal("x/go/unit/" + file))
		ExpectContent(resp, file).ToBeValidGoSource().ToContain(
			"package unit\n",
			"// Units holds each unit.\n//\n// Each call returns a new list.\n"+
				"func Units() []Unit {",
			`{Symbol: "psi", Kind: KindPressure, Factor: 6894.757293168362, `+
				`Aliases: []string{"lbf/in²", "lb/in²"}},`,
			`{Symbol: "°C", Kind: KindTemperature, Factor: 1, Offset: 273.15},`,
		)
	})

	It("Should write the values of a list that has no struct", func() {
		resp := MustGenerate(`
			@go output "x/go/words"

			Kind enum {
				mass = "mass"
			}

			Names const string[] = ["a", "b"]
			Counts const uint8[] = [1, 2]
			Flags const bool[] = [true, false]
			Kinds const Kind[] = [mass]
			Code uint32
			Codes const Code[] = [7]
			Empty const string[] = []
		`, "words", loader, p)
		ExpectContent(resp, file).ToBeValidGoSource().ToContain(
			"func Names() []string {\n\treturn []string{\n\t\t\"a\",\n\t\t\"b\",\n\t}\n}",
			"func Counts() []uint8 {\n\treturn []uint8{\n\t\t1,\n\t\t2,\n\t}\n}",
			"func Flags() []bool {\n\treturn []bool{\n\t\ttrue,\n\t\tfalse,\n\t}\n}",
			"func Kinds() []Kind {\n\treturn []Kind{\n\t\tKindMass,\n\t}\n}",
			"func Codes() []Code {\n\treturn []Code{\n\t\t7,\n\t}\n}",
			"func Empty() []string {\n\treturn []string{}\n}",
		)
	})

	It("Should skip a constant that Go omits", func() {
		resp := MustGenerate(`
			@go output "x/go/words"

			Kind enum {
				mass = "mass"
			}

			Names const string[] = ["a"] {
				@go omit
			}
		`, "words", loader, p)
		Expect(resp.Files).To(BeEmpty())
	})
})
