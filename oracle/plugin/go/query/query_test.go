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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/go/query"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("Go Query Plugin", func() {
	var (
		loader *MockFileLoader
		p      *query.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = query.New(query.DefaultOptions())
	})

	DescribePlugin(
		query.New(query.DefaultOptions()),
		"go/query",
		[]string{"go"},
		[]string{"go/types"},
	)

	DescribeTable("Golden files", func(dir string) {
		ExpectGolden(dir, p)
	}, GoldenCases("testdata"))

	Describe("Generate", func() {
		Context("union entry", func() {
			It(
				"Should reject two @retrieve types in one output",
				func() {
					source := `
					@go output "core/pkg/service/view"

					Base struct {
						key uuid @key
					}

					View union on type extends Base {
						first {
							size int32
						}
						@retrieve
					}

					Other struct {
						key uuid @key
						@retrieve
					}
				`
					req := MustGenerateRequest(source, "view", loader)
					Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
						"only one @retrieve type is allowed per output, found 2",
					)))
				},
			)

			DescribeTable(
				"Should reject a field that a variant drops",
				func(tag, reader string) {
					source := `
					@go output "core/pkg/service/view"

					Base struct {
						key uuid @key
						name string ` + tag + `
					}

					View union on type extends Base {
						first {
							-name
							size int32
						}
						@retrieve
					}
				`
					req := MustGenerateRequest(source, "view", loader)
					Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
						"view.View: a variant drops field name, so no " + reader +
							" can read it",
					)))
				},
				Entry("filter", "@filter", "matcher"),
				Entry("index", "@index lookup", "index"),
				Entry("ref", "@ref on_delete restrict", "index"),
				Entry("search", "@search", "index"),
			)
		})

		Context("search", func() {
			It("Should refuse @search secondary on every @search field", func() {
				source := `
					@go output "core/pkg/service/foo"

					Foo struct {
						key uuid @key
						note string {
							@search secondary
						}
						@resource type "foo"
						@retrieve
					}
				`
				req := MustGenerateRequest(source, "foo", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"foo.Foo: @search secondary needs a @search field that is not secondary",
				)))
			})

			It("Should reject @search on a type", func() {
				source := `
					@go output "core/pkg/service/foo"

					Foo struct {
						key uuid @key
						name string
						@search
					}
				`
				req := MustGenerateRequest(source, "foo", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"foo.Foo: @search goes on the fields to search, not on the type",
				)))
			})

			It(
				"Should reject @search on a field no @retrieve type reads",
				func() {
					source := `
					@go output "core/pkg/service/foo"

					Foo struct {
						key uuid @key
						name string @search
					}
				`
					req := MustGenerateRequest(source, "foo", loader)
					Expect(p.Generate(req)).Error().To(MatchError(
						"foo.Foo: @search field name needs a @retrieve type to read it",
					))
				},
			)

			It(
				"Should reject @search on a field that the @retrieve type removes",
				func() {
					source := `
					@go output "core/pkg/service/foo"

					Base struct {
						key uuid @key
						name string @search
					}

					Foo struct extends Base {
						-name
						@retrieve
					}
				`
					req := MustGenerateRequest(source, "foo", loader)
					Expect(p.Generate(req)).Error().To(MatchError(
						"foo.Base: @search field name needs a @retrieve type " +
							"to read it",
					))
				},
			)

			It(
				"Should reject an @index field that collides with the search index",
				func() {
					source := `
					@go output "core/pkg/service/foo"

					Foo struct {
						key uuid @key
						search string @index lookup
						name string @search
						@retrieve
					}
				`
					req := MustGenerateRequest(source, "foo", loader)
					Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
						"foo.Foo: @index field search collides with the search index",
					)))
				},
			)

			DescribeTable(
				"Should reject @search on a field that is not a string",
				func(field string) {
					source := `
					@go output "core/pkg/service/foo"

					Foo struct {
						key uuid @key
						` + field + ` @search
						@retrieve
					}
				`
					req := MustGenerateRequest(source, "foo", loader)
					Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
						"foo.Foo: @search field text must be a string that is not " +
							"optional",
					)))
				},
				Entry("optional", "text string?"),
				Entry("number", "text int32"),
				Entry("array", "text string[]"),
			)
		})

		Context("filters", func() {
			It("Should reject a @retrieve type with no key", func() {
				source := `
					@go output "core/pkg/service/rack"

					Rack struct {
						name string {
							@filter
						}
						@retrieve
					}
				`
				req := MustGenerateRequest(source, "rack", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"rack.Rack: @retrieve needs a @key field or a @retrieve key",
				)))
			})

			It("Should reject @filter on the @key field", func() {
				source := `
					@go output "core/pkg/service/rack"

					Rack struct {
						key uint32 {
							@key
							@filter
						}
						@resource type "rack"
						@retrieve
					}
				`
				req := MustGenerateRequest(source, "rack", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"rack.Rack: @filter on the @key field key duplicates MatchKeys",
				)))
			})

			DescribeTable("Should reject a unique index it cannot build",
				func(field, message string) {
					source := `
						@go output "core/pkg/service/device"

						Span struct {
							start int64
						}

						Device struct {
							key uuid {
								@key
							}
							` + field + `
							@resource type "device"
							@retrieve
						}
					`
					req := MustGenerateRequest(source, "device", loader)
					Expect(p.Generate(req)).Error().
						To(MatchError(ContainSubstring(message)))
				},
				Entry("with another index",
					"name string {\n@index unique\n@index sorted\n}",
					"cannot hold the field name, which takes another index"),
				Entry("over an array",
					"tags string[] { @index unique }",
					"a unique index cannot hold the field tags, which is not a string"),
				Entry("over any value",
					"value any { @index unique }",
					"cannot hold the field value, which is not a string"),
				Entry("over a struct",
					"span Span { @index unique }",
					"a unique index cannot hold the field span, which is not a string"),
				Entry("over bytes",
					"data bytes { @index unique }",
					"a unique index cannot hold the field data, which is not a string"),
			)

			DescribeTable("Should reject an index on a field that the codec omits",
				func(field string) {
					source := `
						@go output "core/pkg/service/device"

						Rack struct {
							key uint32 @key
							@resource type "rack"
						}

						Device struct {
							key uuid {
								@key
							}
							name string @search
							` + field + `
							@resource type "device"
							@retrieve
						}
					`
					req := MustGenerateRequest(source, "device", loader)
					Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
						"device.Device: the codec omits field spare, so no index can " +
							"read it from a stored entry",
					)))
				},
				Entry("a @ref field", `spare uint32? {
					@ref on_delete detach
					@ref kind use
					@go marshal omit
				}`),
				Entry("an @index field", `spare string {
					@index sorted
					@go marshal omit
				}`),
				Entry("a @search field", `spare string {
					@search
					@go marshal omit
				}`),
			)

			It("Should reject a lookup index on an optional field", func() {
				source := `
					@go output "core/pkg/service/device"

					Device struct {
						key    uuid {
							@key
						}
						serial string? {
							@filter
							@index lookup
						}
						@resource type "device"
						@retrieve
					}
				`
				req := MustGenerateRequest(source, "device", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"device.Device: a lookup index cannot hold the optional field serial",
				)))
			})
		})

		Context("indexes retrieve", func() {
			It("Should reject @filter under @retrieve indexes", func() {
				source := `
					@go output "core/pkg/service/status"

					Status struct {
						key  string { @key }
						name string { @filter }
						@retrieve indexes
					}
				`
				req := MustGenerateRequest(source, "status", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"status.Status: @retrieve indexes generates no matchers, so field " +
						"name cannot take @filter",
				)))
			})
		})

		Context("multiple structs in same output", func() {
			It(
				"Should reject two @retrieve structs in one output",
				func() {
					source := `
					@go output "core/pkg/service/views"

					LinePlot struct {
						key uuid @key
						@retrieve
					}

					Table struct {
						key uuid @key
						@retrieve
					}
				`
					req := MustGenerateRequest(source, "views", loader)
					Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
						"only one @retrieve type is allowed per output, found 2",
					)))
				},
			)
		})
	})
})
