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
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
)

var _ = Describe("UUID defaults", func() {
	var loader *MockFileLoader
	BeforeEach(func() { loader = NewMockFileLoader() })

	const types = `
		Key = uuid
		Ref union on type {
			named { key Key }
			fixed { size uint8 }
		}
	`

	DescribeTable("Should accept the text of a UUID",
		func(source string) {
			_, diag := Analyze(types+source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		},
		Entry("on a uuid field", `
			Cfg struct { id uuid = "7b0b5b0e-6f0a-4f0e-9a53-0d8a3a1c9f01" }
		`),
		Entry("in a union literal", `
			Cfg struct {
				ref Ref = {
					type = "named",
					key  = "7b0b5b0e-6f0a-4f0e-9a53-0d8a3a1c9f01"
				}
			}
		`),
		Entry("the zero UUID as a number", `
			Cfg struct { id Key = 0 }
		`),
	)

	DescribeTable("Should reject any other text",
		func(source, message string) {
			_, diag := Analyze(types+source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(message))
		},
		Entry("on a uuid field", `
			Cfg struct { id uuid = "abc" }
		`, `default of field "id" in "Cfg" holds "abc", which is not a UUID`),
		Entry("an empty text on an alias of a uuid", `
			Cfg struct { id Key = "" }
		`, `default of field "id" in "Cfg" holds "", which is not a UUID`),
		Entry("in a union literal", `
			Cfg struct { ref Ref = { type = "named", key = "abc" } }
		`, `default of field "ref" in "Cfg" holds "abc", which is not a UUID`),
		Entry("in an element of an array", `
			Cfg struct { ids Key[] = ["abc"] }
		`, `default of field "ids" in "Cfg" holds "abc", which is not a UUID`),
	)
})
