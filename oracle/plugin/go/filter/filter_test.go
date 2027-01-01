// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package filter_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/go/filter"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("Go Filter Plugin", func() {
	var (
		loader *MockFileLoader
		p      *filter.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		loader.Add("schemas/x/filter", "@go output \"x/go/filter\"\n"+FilterSchema)
		p = filter.New(filter.DefaultOptions())
	})

	DescribePlugin(
		filter.New(filter.DefaultOptions()),
		"go/filter",
		[]string{"go"},
		[]string{"go/types", "go/query"},
	)

	DescribeTable("Golden files", func(dir string) {
		ExpectGolden(dir, p)
	}, GoldenCases("testdata"))

	Describe("Generate", func() {
		const thing = `
			import "schemas/x/filter"

			@go output "core/pkg/service/thing"

			Kind enum {
				a = "a"
			}
			Span struct {
				start int64
			}
			Thing struct {
				key    uuid     { @key }
				name   string
				active bool
				count  int32
				kind   Kind
				tags   string[]
				owner  uuid     { @filter scalar }
				alias  string   { @filter scalar }
				@retrieve
			}
		`

		It("Should refuse a typed line that calls the presence matcher", func() {
			req := MustGenerateRequest(`
				import "schemas/x/filter"

				@go output "core/pkg/service/device"

				Device struct {
					key    uuid    { @key }
					serial string?
					@retrieve
				}
				Where filter Device {
					serial
					has_serial bool
				}
			`, "device", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"typed line has_serial calls MatchHasSerial",
			)))
		})

		DescribeTable(
			"Should reject a typed line of an operator a hand matcher cannot read",
			func(line, op string) {
				req := MustGenerateRequest(thing+`
				Where filter Thing {
					label `+line+`
				}
			`, "thing", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"filter thing.Where: line label: a hand-written matcher cannot " +
						"interpret the operator " + op,
				)))
			},
			Entry("text", "filter.String", "filter.String"),
			Entry("ordered values", "filter.Ordered<int32>", "filter.Ordered"),
		)

		It("Should take no cursor for a target with no key", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				@go output "core/pkg/service/thing"

				Thing struct {
					name string
					@retrieve
				}
				Where filter Thing {
					name
				}
			`, "thing", loader, p)
			ExpectContent(resp, "request.gen.go").
				ToBeValidGoSource().
				ToNotContain("r.After", "r.Order")
		})

		It("Should reject a target with no @retrieve", func() {
			req := MustGenerateRequest(`
				import "schemas/x/filter"

				@go output "core/pkg/service/thing"

				Thing struct {
					key uuid { @key }
				}
				Where filter Thing {
					key
				}
			`, "thing", loader)
			Expect(p.Generate(req)).Error().To(MatchError(
				"filter thing.Where: the target thing.Thing has no @retrieve, so it has " +
					"no Retrieve or Filter to build on",
			))
		})

		DescribeTable("Should reject an operator member it cannot interpret", func(
			from, to, line, message string,
		) {
			loader.Add(
				"schemas/x/filter",
				`@go output "x/go/filter"`+strings.Replace(FilterSchema, from, to, 1),
			)
			req := MustGenerateRequest(thing+`
				Where filter Thing {
					`+line+`
				}
			`, "thing", loader)
			Expect(p.Generate(req)).Error().To(MatchError(
				"filter thing.Where: line " + line + ": go/filter cannot interpret " +
					message,
			))
		},
			Entry(
				"a member no operator has",
				"regex            string?",
				"ends_with        string?",
				"name",
				"the member ends_with of String",
			),
			Entry(
				"a member of another operator",
				"in T[]?\n\t@pb omit\n}\nOrdered",
				"in T[]?\n\tgt T?\n\t@pb omit\n}\nOrdered",
				"key",
				"the member gt of Set",
			),
		)

		It("Should skip a filter with no Go output", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				Thing struct {
					key uuid { @key }
				}
				Where filter Thing {
					key
				}
			`, "thing", loader, p)
			Expect(resp.Files).To(BeEmpty())
		})

		DescribeTable("Should reject a typed line that calls a generated matcher", func(
			line, function string,
		) {
			req := MustGenerateRequest(`
				import "schemas/x/filter"

				@go output "core/pkg/service/thing"

				Thing struct {
					key    uuid   { @key }
					name   string { @search }
					active bool   { @filter }
					@retrieve
				}
				Where filter Thing {
					`+line+` bool
				}
			`, "thing", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"filter thing.Where: typed line " + line + " calls " + function +
					", which the generated code already declares; rename the line",
			)))
		},
			Entry("for a field matcher", "active", "MatchActive"),
			Entry("for the search filter", "search", "MatchSearch"),
		)

		It("Should reject a constrained type parameter", func() {
			req := MustGenerateRequest(`
				import "schemas/x/filter"

				@go output "core/pkg/service/thing"

				Thing struct<T extends string> {
					key   uuid { @key }
					value T
					@retrieve
				}
				Where filter Thing {
					key
				}
			`, "thing", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"filter thing.Where: the type parameter T of Thing has a constraint",
			)))
		})
	})
})
