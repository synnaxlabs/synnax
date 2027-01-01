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
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/ts/filter"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func TestTSFilter(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Plugin TS Filter Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var _ = Describe("TS Filter Plugin", func() {
	var (
		loader *MockFileLoader
		p      *filter.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		loader.Add(
			"schemas/x/filter",
			"@ts output \"x/ts/src/filter\"\n@py output \"x/py/filter\"\n"+FilterSchema,
		)
		p = filter.New(filter.DefaultOptions())
	})

	DescribePlugin(
		filter.New(filter.DefaultOptions()),
		"ts/filter",
		[]string{"ts"},
		[]string{"ts/types"},
	)

	DescribeTable("Golden files", func(dir string) {
		ExpectGolden(dir, p)
	}, GoldenCases("testdata"))

	Describe("Generate", func() {
		const thing = `
			import "schemas/x/filter"

			@ts output "client/ts/src/thing"
			@py output "client/py/thing"

			Span struct {
				start int64
			}
			Thing struct {
				key        uuid     { @key }
				name       string
				created_at int64
				tags       string[]

				@ts name "Payload"
			}
		`

		It("Should order by key alone without a sorted field", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					key
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").
				ToContain(
					"export const cursor = (record: Payload): Cursor => ({ key: record.key });",
					"export const compareCursors = (a: Cursor, b: Cursor): number =>\n"+
						"  compare.uuids(a.key, b.key);",
				).
				ToNotContain("compareNumbers", "OrderField", "LIST_FIELDS")
		})

		It("Should read the fallback of an empty text", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				@ts output "client/ts/src/thing"

				Thing struct {
					key    uuid   { @key }
					handle string
					name   string = "" {
						@index {
							sorted
							fallback handle
						}
					}
				}
				Where filter Thing {
					key
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").ToContain(
				"    name: /* @__PURE__ */ filter.orderBy(\n" +
					"      (record: Thing): Cursor => ({ key: record.key, name: " +
					"record.name || record.handle }),\n" +
					"      (cursor: Cursor) => cursor.name,\n" +
					"      compare.text,\n    ),",
			)
		})

		It("Should check a handle in any case, whatever its field", func() {
			loader.Add("schemas/x/handle", `
				@ts output "x/ts/src/handle"

				Text = string

				Handle = Text
			`)
			resp := MustGenerate(`
				import "schemas/x/filter"
				import "schemas/x/handle"

				@ts output "client/ts/src/thing"

				Thing struct {
					key    uuid          { @key }
					label  handle.Handle
					handle string
				}
				Where filter Thing {
					label
					handle
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").ToContain(
				"label: filter.matchesHandle,",
				"handle: filter.matchesString,",
			)
		})

		It("Should take no cursor for a target with no key", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				@ts output "client/ts/src/thing"

				Thing struct {
					name string
				}
				Where filter Thing {
					name
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").
				ToNotContain("LIST_FIELDS", "compareCursors", "export const cursor")
		})

		It("Should take no shortcut without a name line", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					key
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").ToNotContain("shortcutZ")
		})

		It("Should read a typed line of a list alias as a list from a value", func() {
			resp := MustGenerate(thing+`
				Spans = Span[]
				List<T> = T[]
				Where filter Thing {
					key
					spans    Spans
					overlaps List<Span>
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").ToContain(
				"spans: filter.listInputZ(spanZ).exactOptional(),",
				"overlaps: filter.listInputZ(spanZ).exactOptional(),",
			).ToNotContain("spansZ")
		})

		Describe("two modules with one name", func() {
			BeforeEach(func() {
				add := func(path, output, typ string) {
					loader.Add(path, `
						@ts output "`+output+`"
						@py output "client/py/`+typ+`"

						`+typ+` struct {
							name string
						}
					`)
				}
				add("schemas/x/color", "x/ts/src/color", "Shade")
				add("schemas/synnax/color", "client/ts/src/color", "Kind")
				add("schemas/synnax/compare", "client/ts/src/compare", "Kind")
			})

			It("Should import each under its own name", func() {
				resp := MustGenerate(`
					import "schemas/x/color"
					import "schemas/synnax/color"
				`+thing+`
					Where filter Thing {
						key
						fill  color.Kind
						shade color.Shade
					}
				`, "thing", loader, p)
				ExpectContent(resp, "where.gen.ts").ToContain(
					"color as xcolor",
					`import { color } from "@/color";`,
					"fill: color.kindZ.exactOptional(),",
					"shade: xcolor.shadeZ.exactOptional(),",
				)
			})

			It("Should keep the name of the module that the template uses", func() {
				resp := MustGenerate(`
					import "schemas/synnax/compare"
				`+thing+`
					Where filter Thing {
						key
						kind compare.Kind
					}
				`, "thing", loader, p)
				ExpectContent(resp, "where.gen.ts").ToContain(
					`import { compare, filter } from "@synnaxlabs/x";`,
					`import { compare as compareModule } from "@/compare";`,
					"kind: compareModule.kindZ.exactOptional(),",
					"compare.uuids(a.key, b.key)",
				)
			})
		})

		Describe("@ts type", func() {
			const counter = `
				import "schemas/x/filter"

				@ts output "client/ts/src/counter"

				Counter struct {
					key    uuid   { @key }
					serial uint64 { @ts type "number" }
					label  uint32 { @ts type "string" }
					count  int64
				}
			`

			It("Should reject a @ts type that names no type", func() {
				req := MustGenerateRequest(strings.Replace(
					counter,
					`@ts type "number"`,
					`@ts type "nothing"`,
					1,
				)+`
					Where filter Counter {
						serial
					}
				`, "counter", loader)
				Expect(p.Generate(req)).Error().To(MatchError(
					"filter counter.Where: line serial reads a field whose @ts type " +
						"nothing is not a type",
				))
			})
		})

		It("Should reject a bare line the response type does not hold", func() {
			req := MustGenerateRequest(`
				import "schemas/x/filter"

				@ts output "client/ts/src/thing"

				Thing struct {
					key  uuid   { @key }
					name string
				}
				Wire struct {
					key uuid
				}
				Where filter Thing {
					name

					@response type Wire
				}
			`, "thing", loader)
			Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
				"filter thing.Where: the bare line name names no field of Wire, " +
					"which the cache holds",
			)))
		})

		It(
			"Should reject a response type with a type parameter and no default",
			func() {
				req := MustGenerateRequest(`
				import "schemas/x/filter"

				@ts output "client/ts/src/thing"

				Thing struct<T> {
					key   uuid { @key }
					value T
				}
				Where filter Thing {
					key
				}
			`, "thing", loader)
				Expect(p.Generate(req)).Error().To(MatchError(
					"filter thing.Where: the type parameter T of Thing needs a default, since " +
						"the matcher names Thing with no type arguments",
				))
			},
		)

		It("Should reject an operator member it cannot check", func() {
			loader.Add(
				"schemas/x/filter",
				"@ts output \"x/ts/src/filter\"\n@py output \"x/py/filter\"\n"+strings.Replace(
					FilterSchema,
					"in T[]?\n\t@pb omit\n}\nOrdered",
					"in T[]?\n\tgt T?\n\t@pb omit\n}\nOrdered",
					1,
				),
			)
			req := MustGenerateRequest(thing+`
				Where filter Thing {
					key
				}
			`, "thing", loader)
			Expect(p.Generate(req)).Error().To(MatchError(
				"filter thing.Where: line key: ts/filter cannot check the member gt of Set",
			))
		})

		It("Should skip a filter with no TypeScript output", func() {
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
	})
})
