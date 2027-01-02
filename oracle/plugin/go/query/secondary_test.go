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

var _ = Describe("Search secondary", func() {
	var (
		loader *MockFileLoader
		p      *query.Plugin
	)
	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = query.New(query.DefaultOptions())
	})

	DescribeTable("Should refuse a @search expression it does not know",
		func(expr, message string) {
			source := `
				@go output "core/pkg/service/foo"

				Foo struct {
					key uuid @key
					name string @search
					description string {
						@search ` + expr + `
					}
					@resource type "foo"
					@retrieve
				}
			`
			req := MustGenerateRequest(source, "foo", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(message)))
		},
		Entry(
			"a misspelled secondary",
			"secondry",
			"foo.Foo: @search field description has unknown expression secondry",
		),
		Entry(
			"secondary with a value",
			"secondary false",
			"foo.Foo: @search field description needs no value for secondary",
		),
	)

	DescribeTable("Should refuse @search secondary on a field that is not a string",
		func(field string) {
			source := `
				@go output "core/pkg/service/foo"

				Foo struct {
					key uuid @key
					name string @search
					` + field + ` {
						@search secondary
					}
					@retrieve
				}
			`
			req := MustGenerateRequest(source, "foo", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"foo.Foo: @search field text must be a string that is not optional",
			)))
		},
		Entry("optional", "text string?"),
		Entry("number", "text int32"),
		Entry("array", "text string[]"),
	)
})
