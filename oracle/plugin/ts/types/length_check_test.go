// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/ts/types"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("Length check messages", func() {
	var (
		loader *MockFileLoader
		p      *types.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = types.New(types.DefaultOptions())
	})

	generate := func(field string) string {
		GinkgoHelper()
		source := `
			@ts output "out"

			Item struct {
				` + field + `
			}
		`
		return MustContentOf(MustGenerate(source, "item", loader, p), "types.gen.ts")
	}

	It("Should name a list field in its required message", func() {
		Expect(generate(`channel_keys uint32[] @validate required`)).
			To(ContainSubstring(`.min(1, "Channel keys is required")`))
	})

	DescribeTable("Should name a list field in its length check",
		func(field string) {
			Expect(generate(field)).
				To(MatchRegexp(`channelKeys: [^\n]*\.min\(\d+, "Channel keys `))
		},
		Entry("a minimum of 1", `channel_keys uint32[] @validate { min_length 1 }`),
		Entry("a minimum of 2", `channel_keys uint32[] @validate { min_length 2 }`),
	)

	It("Should name a nested field in its length check", func() {
		source := `
			@ts output "out"

			Inner struct {
				display_name string @validate { max_length 8 }
			}

			Outer struct {
				inner Inner
			}
		`
		Expect(MustContentOf(MustGenerate(source, "item", loader, p), "types.gen.ts")).
			To(ContainSubstring(`zod.maxLength(8, { label: "Display name" })`))
	})

	It("Should name an optional field in its required message", func() {
		Expect(generate(`data_type string? @validate { min_length 1 }`)).
			To(ContainSubstring(`dataType: z.string().min(1, "Data type is required")`))
	})
})
