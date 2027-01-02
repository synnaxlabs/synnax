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
	"github.com/synnaxlabs/oracle/plugin/ts/constants"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("TS Constants Plugin", func() {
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

	It("Should import a type of a module outside the known packages", func() {
		resp := MustGenerate(`
			@ts output "console/src/unit"

			Unit struct {
				symbol string
			}

			Units const Unit[] = [{ symbol = "m" }]
		`, "unit", loader, p)
		ExpectContent(resp, "constants.gen.ts").
			ToContain(`import { Unit } from "./types.gen";`)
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
