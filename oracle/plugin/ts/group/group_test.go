// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/ts/group"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("TS Group Plugin", func() {
	var (
		loader *MockFileLoader
		p      *group.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = group.New(group.DefaultOptions())
		loader.Add("schemas/resource", `
			@ts output "client/ts/src/resource"

			Type enum {
				device           = "device"
				group            = "group"
				rack             = "rack"
				schematic_symbol = "schematic_symbol"
			}
		`)
		loader.Add("schemas/group", `
			import "schemas/resource"

			@ts output "client/ts/src/group"

			Key = uuid

			Group struct {
				key   Key {
					@key
				}
				scope resource.Type

				@resource type "group"
			}
		`)
	})

	DescribeTable("Golden files", func(dir string) {
		ExpectGolden(dir, p)
	}, GoldenCases("testdata"))

	It("Should have the name, domains, and requirements of a TS plugin", func() {
		Expect(p.Name()).To(Equal("ts/group"))
		Expect(p.Domains()).To(Equal([]string{"ts"}))
		Expect(p.Requires()).To(Equal([]string{"ts/types"}))
	})

	It("Should emit no files when no field carries @group", func() {
		resp := MustGenerate(`
			import "schemas/group"

			Rack struct {
				key   uint32 {
					@key
				}
				group group.Key?

				@resource type "rack"
			}
		`, "rack", loader, p)
		Expect(resp.Files).To(BeEmpty())
	})

	It("Should import the type of a module outside the known packages", func() {
		resp := MustGenerate(`
			@ts output "console/src/group"

			Key = uuid
			Type enum {
				rack = "rack"
			}
			Group struct {
				key   Key {
					@key
				}
				scope Type

				@resource type "group"
			}
			Rack struct {
				key   uint32 {
					@key
				}
				group Key? {
					@group scope rack
				}

				@resource type "rack"
			}
		`, "group", NewMockFileLoader(), p)
		ExpectContent(resp, "members.gen.ts").
			ToContain(`import { Type } from "./types.gen";`)
	})

	It("Should return the error of a malformed @group", func() {
		req := MustGenerateRequest(`
			import "schemas/group"

			Rack struct {
				key   uint32 {
					@key
				}
				group group.Key? {
					@group pinned
				}

				@resource type "rack"
			}
		`, "rack", loader)
		Expect(p.Generate(req)).Error().
			To(MatchError("rack.Rack.group: @group needs a scope"))
	})
})
