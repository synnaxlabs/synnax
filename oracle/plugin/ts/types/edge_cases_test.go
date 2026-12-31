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

var _ = Describe("Edge Cases", func() {
	var (
		loader *MockFileLoader
		p      *types.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = types.New(types.DefaultOptions())
	})

	Describe("Resource key zero values", func() {
		It("Should emit a string zero for uuid keys", func() {
			source := `
				@ts output "out"

				Item struct {
					key uuid @key
					@resource type "item"
				}
			`
			resp := MustGenerate(source, "item", loader, p)
			content := MustContentOf(resp, "types.gen.ts")
			Expect(content).To(ContainSubstring(`""`))
		})

		It("Should emit a numeric zero for int32 keys", func() {
			source := `
				@ts output "out"

				Item struct {
					key int32 @key
					@resource type "item"
				}
			`
			resp := MustGenerate(source, "item", loader, p)
			content := MustContentOf(resp, "types.gen.ts")
			Expect(content).To(ContainSubstring(`resourceID(0)`))
		})

		DescribeTable(
			"Should emit a numeric zero for narrow unsigned keys",
			func(width string) {
				source := `
				@ts output "out"

				Item struct {
					key ` + width + ` @key
					@resource type "item"
				}
			`
				resp := MustGenerate(source, "item", loader, p)
				content := MustContentOf(resp, "types.gen.ts")
				Expect(content).To(ContainSubstring(`resourceID(0)`))
			},
			Entry("uint12", "uint12"),
			Entry("uint20", "uint20"),
		)

		It("Should emit a boolean zero for bool keys", func() {
			source := `
				@ts output "out"

				Item struct {
					key bool @key
					@resource type "item"
				}
			`
			resp := MustGenerate(source, "item", loader, p)
			content := MustContentOf(resp, "types.gen.ts")
			Expect(content).To(ContainSubstring(`resourceID(false)`))
		})
	})

	Describe("Type parameter constraints", func() {
		It(
			"Should produce a typeof enum fallback for type-param fields constrained on an enum",
			func() {
				source := `
				@ts output "out"

				Variant enum {
					primary  = "primary"
					secondary = "secondary"
				}

				Holder struct<V extends Variant> {
					value V
				}
			`
				resp := MustGenerate(source, "holder", loader, p)
				content := MustContentOf(resp, "types.gen.ts")
				Expect(content).To(ContainSubstring("variantZ"))
			},
		)
	})

	Describe("Auto-generated key defaults", func() {
		It(
			"Should emit id.create() default for string key fields with create",
			func() {
				source := `
				@ts output "out"

				Item struct {
					key string = create {
						@key
					}
					name string
				}
			`
				resp := MustGenerate(source, "item", loader, p)
				content := MustContentOf(resp, "types.gen.ts")
				Expect(content).To(ContainSubstring(".default(id.create)"))
			},
		)

		It(
			"Should emit uuid.create() default for uuid key fields with create",
			func() {
				source := `
				@ts output "out"

				Item struct {
					key uuid = create {
						@key
					}
					name string
				}
			`
				resp := MustGenerate(source, "item", loader, p)
				content := MustContentOf(resp, "types.gen.ts")
				Expect(content).To(ContainSubstring(".default(uuid.create)"))
			},
		)
	})
})
