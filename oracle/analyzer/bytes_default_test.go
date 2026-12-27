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

var _ = Describe("Bytes defaults", func() {
	var loader *MockFileLoader
	BeforeEach(func() { loader = NewMockFileLoader() })

	DescribeTable("Should accept the empty bytes",
		func(source string) {
			_, diag := Analyze(source, "test", loader)
			Expect(diag).To(HaveNoDiagnostics())
		},
		Entry("on a bytes field", `
			Cfg struct { data bytes = "" }
		`),
		Entry("on an alias of bytes", `
			Data = bytes
			Cfg struct { data Data = "" }
		`),
	)

	DescribeTable("Should reject any other default",
		func(source string) {
			_, diag := Analyze(source, "test", loader)
			Expect(diag.Ok()).To(BeFalse())
			Expect(diag.String()).To(ContainSubstring(
				`default of field "data" in "Cfg" must be "", the empty bytes`,
			))
		},
		Entry("a string", `
			Cfg struct { data bytes = "abc" }
		`),
		Entry("a string on an alias of bytes", `
			Data = bytes
			Cfg struct { data Data = "abc" }
		`),
	)
})
