// Copyright 2027 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/oracle/plugin/cpp/constants"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("C++ Constants Plugin", func() {
	var (
		loader *MockFileLoader
		p      *constants.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = constants.New(constants.DefaultOptions())
	})

	DescribeTable("Golden files", func(dir string) {
		ExpectGolden(dir, p)
	}, GoldenCases("testdata"))

	It("Should have the name, domains, and requirements of a C++ plugin", func() {
		Expect(p.Name()).To(Equal("cpp/constants"))
		Expect(p.Domains()).To(Equal([]string{"cpp"}))
		Expect(p.Requires()).To(Equal([]string{"cpp/types"}))
	})

	It("Should emit no files when no schema declares a constant", func() {
		resp := MustGenerate(`
			@cpp output "x/cpp/unit"

			Unit struct {
				symbol string
			}
		`, "unit", loader, p)
		Expect(resp.Files).To(BeEmpty())
	})

	It("Should skip a constant that C++ omits", func() {
		resp := MustGenerate(`
			@cpp output "x/cpp/words"

			Kind enum {
				mass = "mass"
			}

			Names const string[] = ["a"] {
				@cpp omit
			}
		`, "words", loader, p)
		Expect(resp.Files).To(BeEmpty())
	})
})
