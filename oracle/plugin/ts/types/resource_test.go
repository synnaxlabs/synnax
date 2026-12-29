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

var _ = Describe("Resource Generation", func() {
	var (
		loader *MockFileLoader
		p      *types.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = types.New(types.DefaultOptions())
	})

	It("Should emit resource metadata with a uuid key", func() {
		source := `
			@ts output "out"

			Policy struct {
				key  uuid @key
				name string

				@resource type "policy"
			}
		`
		resp := MustGenerate(source, "policy", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(
				`resource.createIDFactory`,
				`"policy"`,
				`resourceID`,
			)
	})

	It("Should emit resource metadata with a string key", func() {
		source := `
			@ts output "out"

			Label struct {
				key  string @key
				name string

				@resource type "label"
			}
		`
		resp := MustGenerate(source, "label", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(
				`"label"`,
				`resourceID`,
			)
	})

	It("Should respect a @ts type override on the key field", func() {
		source := `
			@ts output "out"

			Item struct {
				key  uint64 @key { @ts type "string" }
				name string

				@resource type "item"
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(`"item"`)
	})

	It(
		"Should respect a @ts type override on the key's distinct type definition",
		func() {
			source := `
			@ts output "out"

			Key uint64 {
				@ts type "string"
			}

			Item struct {
				key  Key @key
				name string

				@resource type "item"
			}
		`
			resp := MustGenerate(source, "item", loader, p)
			ExpectContent(resp, "types.gen.ts").
				ToContain(`"item"`)
		},
	)

	It("Should emit resource metadata for a union", func() {
		source := `
			@ts output "out"

			Base struct {
				key uuid @key
			}

			View union on type extends Base {
				first {
					name string
				}
				second {
					size int32
				}

				@resource type "view"
			}
		`
		resp := MustGenerate(source, "view", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(
				`export const resourceID = resource.createIDFactory<Key>("view");`,
				`export const TYPE_RESOURCE_ID = resourceID("");`,
			)
	})

	It(
		"Should emit resource metadata for a union whose base has another output",
		func() {
			source := `
			@ts output "out"

			Key = uuid

			Base struct {
				key Key @key

				@ts output "out/base"
			}

			View union on type extends Base {
				first {
					name string
				}

				@resource type "view"
			}
		`
			resp := MustGenerate(source, "view", loader, p)
			ExpectContent(resp, "out/types.gen.ts").
				ToContain(`export const resourceID = resource.createIDFactory<Key>("view");`)
		},
	)

	DescribeTable(
		"Should give a number key the zero of a number",
		func(width string) {
			source := `
			@ts output "out"

			Key = ` + width + `

			Item struct {
				key Key @key

				@resource type "item"
			}
		`
			resp := MustGenerate(source, "item", loader, p)
			ExpectContent(resp, "types.gen.ts").
				ToContain(`export const TYPE_RESOURCE_ID = resourceID(0);`)
		},
		Entry("uint12", "uint12"),
		Entry("uint20", "uint20"),
		Entry("uint32", "uint32"),
	)

	DescribeTable(
		"Should give a key with a number override the zero of a number",
		func(override string) {
			source := `
			@ts output "out"

			Key string {
				@ts type "` + override + `"
			}

			Item struct {
				key Key @key

				@resource type "item"
			}
		`
			resp := MustGenerate(source, "item", loader, p)
			ExpectContent(resp, "types.gen.ts").
				ToContain(`export const TYPE_RESOURCE_ID = resourceID(0);`)
		},
		Entry("number", "number"),
		Entry("safe_int", "safe_int"),
		Entry("safe_uint", "safe_uint"),
	)

	It(
		"Should not emit resource metadata for structs without @resource",
		func() {
			source := `
			@ts output "out"

			Plain struct {
				key  uuid @key
				name string
			}
		`
			resp := MustGenerate(source, "plain", loader, p)
			content := MustContentOf(resp, "types.gen.ts")
			Expect(content).ToNot(ContainSubstring("resourceID"))
		},
	)
})
