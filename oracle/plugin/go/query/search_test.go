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

var _ = Describe("Nested search", func() {
	var (
		loader *MockFileLoader
		p      *query.Plugin
	)
	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = query.New(query.DefaultOptions())
	})

	// foo returns a schema whose retrieved type Foo holds field, beside types.
	foo := func(types, field string) string {
		return `
			@go output "core/pkg/service/foo"

			Label = string

			` + types + `

			Foo struct {
				key uuid @key
				name string @search
				` + field + `
				@resource type "foo"
				@retrieve
			}
		`
	}

	It("Should weigh a @search secondary field in an array of structs below the "+
		"top-level fields", func() {
		resp := MustGenerate(foo(`
			Message struct {
				key uuid
				name string {
					@search secondary
				}
			}
		`, "messages Message[]"), "foo", loader, p)
		ExpectContent(resp, "retrieve.gen.go").
			ToPreserveOrder(
				"search: gorp.NewWeightedSearchIndex[uuid.UUID, *Foo](",
				"func(e *Foo) []string {",
				"return []string{e.Name}",
				"},",
				"func(e *Foo) []string {",
				"var texts []string",
				"for _, v1 := range e.Messages {",
				"texts = append(texts, v1.Name)",
				"}",
				"return texts",
				"},",
				"),",
			).
			ToNotContain("gorp.NewSearchIndex[").
			ToBeValidGoSource()
	})

	DescribeTable("Should add the text of a nested @search field to the text of the "+
		"top-level fields",
		func(types, field string, lines []string) {
			resp := MustGenerate(foo(types, field), "foo", loader, p)
			ExpectContent(resp, "retrieve.gen.go").
				ToPreserveOrder(append([]string{
					"search: gorp.NewSearchIndex[uuid.UUID, *Foo](",
					"func(e *Foo) []string {",
					"texts := []string{e.Name}",
				}, append(lines, "return texts")...)...).
				ToNotContain("NewWeightedSearchIndex").
				ToBeValidGoSource()
		},
		Entry("an array of structs", `
			Message struct {
				name string @search
			}
		`, "messages Message[]", []string{
			"for _, v1 := range e.Messages {",
			"texts = append(texts, v1.Name)",
		}),
		Entry("a struct", `
			Detail struct {
				note string @search
			}
		`, "detail Detail", []string{
			"texts = append(texts, e.Detail.Note)",
		}),
		Entry("an optional struct with a field of a distinct string type", `
			Detail struct {
				label Label @search
			}
		`, "detail Detail?", []string{
			"if e.Detail != nil {",
			"texts = append(texts, string(e.Detail.Label))",
		}),
		Entry("an optional fixed-size array of structs", `
			Message struct {
				name string @search
			}
		`, "messages Message[4]?", []string{
			"if e.Messages != nil {",
			"for _, v1 := range e.Messages {",
			"texts = append(texts, v1.Name)",
		}),
		Entry("arrays of structs in arrays of structs", `
			Message struct {
				name string @search
			}
			Group struct {
				messages Message[]
			}
		`, "groups Group[]", []string{
			"for _, v1 := range e.Groups {",
			"for _, v2 := range v1.Messages {",
			"texts = append(texts, v2.Name)",
		}),
		Entry("a string field and a field of a distinct string type in one struct", `
			Message struct {
				name string @search
				label Label @search
			}
		`, "messages Message[]", []string{
			"for _, v1 := range e.Messages {",
			"texts = append(texts, v1.Name)",
			"}",
			"for _, v2 := range e.Messages {",
			"texts = append(texts, string(v2.Label))",
		}),
	)

	It("Should read a nested @search field through the base of a union", func() {
		source := `
			@go output "core/pkg/service/view"

			Message struct {
				name string @search
			}

			Base struct {
				key uuid @key
				name string @search
				messages Message[]
			}

			View union on type extends Base {
				first {
					size int32
				}
				@retrieve
			}
		`
		resp := MustGenerate(source, "view", loader, p)
		ExpectContent(resp, "retrieve.gen.go").
			ToPreserveOrder(
				"texts := []string{e.Base().Name}",
				"for _, v1 := range e.Base().Messages {",
				"texts = append(texts, v1.Name)",
			).
			ToBeValidGoSource()
	})

	It("Should refuse a nested @search field with no top-level @search field",
		func() {
			source := `
				@go output "core/pkg/service/foo"

				Message struct {
					name string @search
				}

				Foo struct {
					key uuid @key
					messages Message[]
					@resource type "foo"
					@retrieve
				}
			`
			req := MustGenerateRequest(source, "foo", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"foo.Foo: a @search field below the top-level fields needs a " +
					"top-level @search field",
			)))
		},
	)

	DescribeTable("Should refuse a nested @search field that search cannot read",
		func(types, field, message string) {
			req := MustGenerateRequest(foo(types, field), "foo", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(message)))
		},
		Entry("below a map", `
			Message struct {
				name string @search
			}
		`, "messages map<string, Message>",
			"foo.Foo: search cannot read the @search fields below messages, "+
				"which holds a map or a union",
		),
		Entry("below a union", `
			Message union on type {
				named {
					name string @search
				}
			}
		`, "message Message",
			"foo.Foo: search cannot read the @search fields below message, "+
				"which holds a map or a union",
		),
		Entry("below a union in an array of structs", `
			Pick union on type {
				named {
					name string @search
				}
			}
			Message struct {
				pick Pick
			}
		`, "messages Message[]",
			"foo.Foo: search cannot read the @search fields below messages.pick, "+
				"which holds a map or a union",
		),
		Entry("inside a recursive type", `
			Node struct {
				name string @search
				children Node[]
			}
		`, "root Node",
			"foo.Foo: @search fields inside the recursive type Node are not supported",
		),
		Entry("a field that is not a string", `
			Message struct {
				size int32 @search
			}
		`, "messages Message[]",
			"foo.Foo: @search field messages.size must be a string that is not "+
				"optional",
		),
		Entry("a field with an unknown expression", `
			Message struct {
				name string {
					@search secondry
				}
			}
		`, "messages Message[]",
			"foo.Foo: @search field messages.name has unknown expression secondry",
		),
	)

	It("Should refuse a nested @search secondary field when every @search field is "+
		"secondary", func() {
		source := `
			@go output "core/pkg/service/foo"

			Message struct {
				name string {
					@search secondary
				}
			}

			Foo struct {
				key uuid @key
				name string {
					@search secondary
				}
				messages Message[]
				@resource type "foo"
				@retrieve
			}
		`
		req := MustGenerateRequest(source, "foo", loader)
		Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
			"foo.Foo: @search secondary needs a @search field that is not secondary",
		)))
	})
})
