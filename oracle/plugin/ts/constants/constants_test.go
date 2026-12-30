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
	"github.com/synnaxlabs/oracle/plugin/ts/constants"
	. "github.com/synnaxlabs/oracle/testutil"
)

const file = "constants.gen.ts"

var _ = Describe("TS Constants Plugin", func() {
	var (
		loader *MockFileLoader
		p      *constants.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = constants.New(constants.DefaultOptions())
	})

	It("Should have the name, domains, and requirements of a TS plugin", func() {
		Expect(p.Name()).To(Equal("ts/constants"))
		Expect(p.Domains()).To(Equal([]string{"ts"}))
		Expect(p.Requires()).To(Equal([]string{"ts/types"}))
	})

	It("Should emit no files when no schema declares a constant", func() {
		resp := MustGenerate(`
			@ts output "x/ts/src/unit"

			Unit struct {
				symbol string
			}
		`, "unit", loader, p)
		Expect(resp.Files).To(BeEmpty())
	})

	It("Should write a read-only array of structs with every field", func() {
		resp := MustGenerate(`
			@ts output "x/ts/src/unit"

			Kind enum {
				pressure    = "pressure"
				flow_rate   = "flow rate"
			}

			Unit struct {
				symbol     string
				kind       Kind
				factor     float64
				offset     float64  = 0.0
				loose_with string[] = []
			}

			BaseUnits const Unit[] = [
				{
					symbol = "psi",
					kind = pressure,
					factor = 6894.757293168362,
					loose_with = ["psig"]
				},
				{ symbol = "L/min", kind = flow_rate, factor = 0.5, offset = 1.5 }
			] {
				@doc value "holds each unit."
			}
		`, "unit", loader, p)
		Expect(resp.Files).To(HaveLen(1))
		Expect(resp.Files[0].Path).To(Equal("x/ts/src/unit/" + file))
		ExpectContent(resp, file).ToContain(
			`import { Unit } from "@/unit/types.gen";`,
			"/** BASE_UNITS holds each unit. */\n"+
				"export const BASE_UNITS: readonly Unit[] = [",
			`{ symbol: "psi", kind: "pressure", factor: 6894.757293168362, `+
				`offset: 0, looseWith: ["psig"] },`,
			`{ symbol: "L/min", kind: "flow rate", factor: 0.5, offset: 1.5, `+
				`looseWith: [] },`,
		)
	})

	It("Should write the values of a list that has no struct", func() {
		resp := MustGenerate(`
			@ts output "x/ts/src/words"

			Kind enum {
				mass = "mass"
			}

			Names const string[] = ["a"]
			Counts const uint8[] = [1]
			Flags const bool[] = [true]
			Kinds const Kind[] = [mass]
			Code uint32
			Codes const Code[] = [7]
			Empty const string[] = []
		`, "words", loader, p)
		ExpectContent(resp, file).ToContain(
			"export const NAMES: readonly string[] = [\n  \"a\",\n];",
			"export const COUNTS: readonly number[] = [\n  1,\n];",
			"export const FLAGS: readonly boolean[] = [\n  true,\n];",
			"export const KINDS: readonly Kind[] = [\n  \"mass\",\n];",
			"export const CODES: readonly Code[] = [\n  7,\n];",
			"export const EMPTY: readonly string[] = [];",
			`import { Code, Kind } from "@/words/types.gen";`,
		)
	})

	It("Should leave out a field that TypeScript omits", func() {
		resp := MustGenerate(`
			@go output "x/go/unit"
			@ts output "x/ts/src/unit"

			Unit struct {
				symbol string
				note   string {
					@ts omit
				}
			}

			Units const Unit[] = [{ symbol = "psi", note = "US" }]
		`, "unit", loader, p)
		ExpectContent(resp, file).
			ToContain(`{ symbol: "psi" },`).
			ToNotContain("US")
	})

	It("Should skip a constant that TypeScript omits", func() {
		resp := MustGenerate(`
			@ts output "x/ts/src/words"

			Kind enum {
				mass = "mass"
			}

			Names const string[] = ["a"] {
				@ts omit
			}
		`, "words", loader, p)
		Expect(resp.Files).To(BeEmpty())
	})
})
