// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package query_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/go/query"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("@group namespaced", func() {
	var (
		loader *MockFileLoader
		p      *query.Plugin
	)
	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = query.New(query.DefaultOptions())
		loader.Add("schemas/resource", `
			@go output "core/pkg/service/resource"

			Type enum {
				channel = "channel"
				device  = "device"
				group   = "group"
				project = "project"
				rack    = "rack"
			}
		`)
		loader.Add("schemas/project", `
			@go output "core/pkg/service/project"

			Key = uuid

			Project struct {
				key  Key {
					@key
				}
				name string

				@resource type "project"
			}
		`)
		loader.Add("schemas/group", `
			import "schemas/resource"

			@go output "core/pkg/service/group"

			Key = uuid

			Group struct {
				key   Key {
					@key
				}
				name  string
				scope resource.Type

				@resource type "group"
			}
		`)
	})

	It("Should build the sibling index in the indexes bundle", func() {
		resp := MustGenerate(`
			import "schemas/group"

			@go output "core/pkg/service/channel"

			Key = uint32

			Channel struct {
				key   Key {
					@key
				}
				name  string {
					@index sorted
				}
				group group.Key? {
					@group scope channel
					@group namespaced
				}

				@resource type "channel"
				@retrieve
			}
		`, "channel", loader, p)
		ExpectContent(resp, "retrieve.gen.go").
			ToBeValidGoSource().
			ToContain(
				`"github.com/synnaxlabs/synnax/core/pkg/service/group"`,
				"sibling *gorp.UniqueIndex[Key, *Channel, group.Sibling]",
				"sibling: group.NewMemberIndex[Key, *Channel](",
				"resource.TypeChannel,",
				"func(e *Channel) group.Sibling {",
				"var s group.Sibling",
				"s.Parent = *e.Group",
				"s.Name = e.Name",
				"i.sibling,",
			)
	})

	DescribeTable(
		"Should place a record in its group, or else in its project",
		func(
			groupType, projectType, place string,
		) {
			resp := MustGenerate(`
			import "schemas/group"
			import "schemas/project"

			@go output "core/pkg/service/channel"

			Channel struct {
				key     uint32 {
					@key
				}
				name    string
				group   `+groupType+` {
					@group scope channel
					@group namespaced
					@group tiered
				}
				project `+projectType+`

				@resource type "channel"
				@retrieve
			}
		`, "channel", loader, p)
			ExpectContent(resp, "retrieve.gen.go").
				ToBeValidGoSource().
				ToContain("var s group.Sibling\n" + place + "\t\t\t\ts.Name = e.Name\n")
		},
		Entry(
			"that is optional",
			"group.Key?",
			"project.Key?",
			`				if e.Group != nil {
					s.Parent = *e.Group
				}
				if e.Group == nil && e.Project != nil {
					s.Project = *e.Project
				}
`,
		),
		Entry(
			"that each record has",
			"group.Key?",
			"project.Key",
			`				if e.Group != nil {
					s.Parent = *e.Group
				}
				if e.Group == nil {
					s.Project = e.Project
				}
`,
		),
		Entry("which never places a record that is always in a group",
			"group.Key", "project.Key?", `				s.Parent = e.Group
`),
	)

	It("Should place a record with a handle by its handle", func() {
		resp := MustGenerate(`
			import "schemas/group"

			@go output "core/pkg/service/channel"

			Handle string

			Channel struct {
				key    uint32 {
					@key
				}
				handle Handle
				name   string
				group  group.Key? {
					@group scope channel
					@group namespaced
				}

				@resource type "channel"
				@retrieve
			}
		`, "channel", loader, p)
		ExpectContent(resp, "retrieve.gen.go").
			ToBeValidGoSource().
			ToContain("s.Name = string(e.Handle)").
			ToNotContain("s.Name = e.Name")
	})

	It("Should take the space from the scope, not the resource type", func() {
		resp := MustGenerate(`
			import "schemas/group"

			@go output "core/pkg/service/rack"

			Rack struct {
				key   uint32 {
					@key
				}
				name  string
				group group.Key? {
					@group scope device
					@group namespaced
				}

				@resource type "rack"
				@retrieve
			}
		`, "rack", loader, p)
		ExpectContent(resp, "retrieve.gen.go").
			ToContain("resource.TypeDevice,").
			ToNotContain("resource.TypeRack,")
	})

	It("Should refuse two namespaced members in one package", func() {
		req := MustGenerateRequest(`
			import "schemas/group"

			@go output "core/pkg/service/rack"

			Rack struct {
				key   uint32 {
					@key
				}
				name  string
				group group.Key? {
					@group scope device
					@group namespaced
				}

				@resource type "rack"
				@retrieve
			}

			Device struct {
				key   string {
					@key
				}
				name  string
				group group.Key? {
					@group scope device
					@group namespaced
				}

				@resource type "device"
				@retrieve
			}
		`, "rack", loader)
		Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
			"only one @retrieve type is allowed per output, found 2",
		)))
	})

	It("Should not import its own package for a member in the group package", func() {
		loader.Add("schemas/group", `
			@go output "core/pkg/service/group"

			Key = uuid

			Type enum {
				channel = "channel"
			}

			Group struct {
				key   Key {
					@key
				}
				name  string
				scope Type
			}

			Channel struct {
				key   uint32 {
					@key
				}
				name  string
				group Key? {
					@group scope channel
					@group namespaced
				}

				@resource type "channel"
				@retrieve
			}
		`)
		resp := MustGenerateMulti(loader, p)
		ExpectContent(resp, "retrieve.gen.go").
			ToBeValidGoSource().
			ToContain("sibling: NewMemberIndex[uint32, *Channel](", "TypeChannel,").
			ToNotContain(`"github.com/synnaxlabs/synnax/core/pkg/service/group"`)
	})

	It("Should build no sibling index for a member that is not namespaced", func() {
		resp := MustGenerate(`
			import "schemas/group"

			@go output "core/pkg/service/rack"

			Rack struct {
				key   uint32 {
					@key
				}
				name  string {
					@index sorted
				}
				group group.Key? {
					@group scope device
				}

				@resource type "rack"
				@retrieve
			}
		`, "rack", loader, p)
		ExpectContent(resp, "retrieve.gen.go").ToNotContain("sibling", "NewMemberIndex")
	})
})
