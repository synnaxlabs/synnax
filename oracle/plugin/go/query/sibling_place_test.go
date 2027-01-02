// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package query_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/go/query"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("@index sibling", func() {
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
				group     = "group"
				project   = "project"
				schematic = "schematic"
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

	// schematic returns the schema of a schematic whose name has the marks name.
	schematic := func(name string) string {
		return `
			import "schemas/group"
			import "schemas/project"

			@go output "core/pkg/service/schematic"

			Key = uuid

			Schematic struct {
				key      Key {
					@key
				}
				name     string {
					` + name + `
				}
				internal bool = false
				hidden   bool?
				owner    string?
				title    string
				group    group.Key? {
					@group scope project
				}
				project  project.Key?

				@resource type "schematic"
				@retrieve
			}
		`
	}

	DescribeTable("Should refuse", func(name, message string) {
		req := MustGenerateRequest(schematic(name), "schematic", loader)
		Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(message)))
	},
		Entry(
			"an exemption with no sibling mark",
			"@index exempt internal",
			"@index exempt needs @index sibling",
		),
		Entry(
			"a space with no sibling mark",
			`@index space "view"`,
			"@index space needs @index sibling",
		),
		Entry(
			"a space with no name",
			"@index sibling\n@index space",
			"@index space takes one name in quotes",
		),
		Entry(
			"a space with an empty name",
			`@index sibling
			@index space ""`,
			"@index space takes one name in quotes",
		),
		Entry(
			"a space that is a field",
			"@index sibling\n@index space title",
			"@index space takes one name in quotes",
		),
		Entry(
			"a field that does not exist",
			"@index sibling folder",
			`@index sibling names "folder", which is not a field`,
		),
		Entry(
			"a place that is neither a group nor a project",
			"@index sibling title",
			"@index sibling takes an optional group.Key or project.Key, not title",
		),
		Entry(
			"an exemption by a field that does not exist",
			"@index sibling\n@index exempt draft",
			`@index exempt names "draft", which is not a field`,
		),
		Entry(
			"an exemption by a required string with no value",
			"@index sibling\n@index exempt title",
			"a string and its value, not title",
		),
		Entry(
			"an exemption by an optional bool",
			"@index sibling\n@index exempt hidden",
			"@index exempt takes a bool, an optional field, or a string and its "+
				"value, not hidden",
		),
		Entry(
			"an exemption with no field",
			"@index sibling\n@index exempt",
			"@index exempt takes the name of a field",
		),
		Entry(
			"an exemption by a value alone",
			`@index sibling
			@index exempt "Draft"`,
			`@index exempt takes the name of a field before the value "Draft"`,
		),
		Entry(
			"an exemption by a second value of one field",
			`@index sibling
			@index exempt title "Draft" "Old"`,
			`@index exempt takes the name of a field before the value "Old"`,
		),
		Entry(
			"an exemption by the value of an optional field",
			`@index sibling
			@index exempt owner "Draft"`,
			"@index exempt takes a value for a required string, not for owner",
		),
		Entry(
			"a unique index on the same name",
			"@index sibling\n@index unique",
			"which takes another index",
		),
	)

	DescribeTable("Should refuse the mark on a name that is not a string", func(
		decl, field string,
	) {
		req := MustGenerateRequest(`
			@go output "core/pkg/service/label"

			`+decl+`

			Label struct {
				key  uuid {
					@key
				}
				name `+field+` {
					@index sibling
				}

				@resource type "label"
				@retrieve
			}
		`, "label", loader)
		Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
			"@index sibling goes on a required string called name or on a required " +
				"handle, not on name",
		)))
	},
		Entry("an alias of a number", "Name = uint32", "Name"),
		Entry("a distinct string", "Name string", "Name"),
		Entry("an optional alias of string", "Name = string", "Name?"),
	)

	It("Should refuse the mark on a field that is not the name or the handle", func() {
		req := MustGenerateRequest(`
			@go output "core/pkg/service/label"

			Label struct {
				key   uuid {
					@key
				}
				title string {
					@index sibling
				}

				@resource type "label"
				@retrieve
			}
		`, "label", loader)
		Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
			"@index sibling goes on a required string called name or on a required " +
				"handle, not on title",
		)))
	})

	It("Should refuse the mark on a record with no resource type", func() {
		req := MustGenerateRequest(`
			@go output "core/pkg/service/label"

			Label struct {
				key  uuid {
					@key
				}
				name string {
					@index sibling
				}

				@retrieve
			}
		`, "label", loader)
		Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
			"@index sibling needs @resource type on the record",
		)))
	})

	It("Should refuse the mark in schemas with no group record", func() {
		req := MustGenerateRequest(`
			@go output "core/pkg/service/label"

			Label struct {
				key  uuid {
					@key
				}
				name string {
					@index sibling
				}

				@resource type "label"
				@retrieve
			}
		`, "label", loader)
		Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
			"@index sibling needs a group record in the schemas",
		)))
	})

	Describe("on a handle", func() {
		// schematic returns the schema of a record whose handle and name have the
		// marks.
		schematic := func(handle, name string) string {
			return `
				import "schemas/group"
				import "schemas/project"

				@go output "core/pkg/service/schematic"

				Handle = string

				Schematic struct {
					key      uuid {
						@key
					}
					handle   Handle = "" {
						` + handle + `
					}
					name     string {
						` + name + `
					}
					internal bool = false
					group    group.Key? {
						@group scope project
					}
					project  project.Key?

					@resource type "schematic"
					@retrieve
				}
			`
		}

		It("Should refuse the mark on an optional handle", func() {
			schema := strings.Replace(
				schematic("@index sibling", ""), `Handle = ""`, "Handle?", 1,
			)
			req := MustGenerateRequest(schema, "schematic", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"or on a required handle, not on handle",
			)))
		})

		It("Should refuse a handle of a record with no name", func() {
			req := MustGenerateRequest(`
				import "schemas/group"

				@go output "core/pkg/service/label"

				View struct {
					key   uuid {
						@key
					}
					group group.Key? {
						@group scope project
					}

					@resource type "schematic"
				}

				Label struct {
					key    uuid {
						@key
					}
					handle string {
						@index sibling
					}

					@resource type "label"
					@retrieve
				}
			`, "label", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				`@index sibling names "name", which is not a field`,
			)))
		})
	})
})
