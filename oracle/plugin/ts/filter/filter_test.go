// Copyright 2026 Synnax Labs, Inc.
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

		It("Should check the shared fields and tag of a union", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				@ts output "client/ts/src/view"

				Type enum {
					first = "first"
				}
				Base struct {
					key  uuid   { @key }
					name string
				}
				View union on type Type extends Base {
					first { size int32 }
				}

				Where filter View {
					name
					type
				}
			`, "view", loader, p)
			ExpectContent(resp, "where.gen.ts").ToContain(
				"filter.createMatcher<View, Where, \"name\" | \"type\">({",
				"name: filter.matchesString,",
				"type: filter.matchesSet,",
			)
		})

		It("Should check each bare line with its operator", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					key
					name
					created_at
					tags
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").
				ToContain(
					`import { compare, filter } from "@synnaxlabs/x";`,
					`import * as z from "zod";`,
					`import { Cursor, Payload, Where } from "@/thing/types.gen";`,
					"filter.createMatcher<Payload, Where, \"key\" | \"name\" | "+
						"\"createdAt\" | \"tags\">({",
					"export const matches = (record: Payload, where?: Where): boolean =>\n"+
						"  matcher.matches({}, record, where);",
					" * @returns whether only the Core can check where, because it holds a "+
						"regex. An absent\n * where is not server-computed.",
					"export const serverComputed = (where?: Where): boolean =>\n"+
						"  matcher.serverComputed({}, where);",
					"key: filter.matchesSet,",
					"name: filter.matchesString,",
					"createdAt: filter.matchesOrdered,",
					"tags: filter.matchesContains,",
				).
				ToNotContain("Lines", "@throws")
		})

		It("Should take typed lines from the Lines table", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					key
					overlaps Span
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").
				ToContain(
					`export type Lines = filter.Lines<Payload, Where, "overlaps">;`,
					`filter.createMatcher<Payload, Where, "key", keyof Lines>({`,
					"export const matches: (lines: Lines, record: Payload, where?: "+
						"Where) => boolean =\n  matcher.matches;",
					" * @throws {Error} if where is server-computed",
					"export const serverComputed: (lines: Lines, where?: Where) => "+
						"boolean =\n  matcher.serverComputed;",
				).
				ToNotContain("overlaps: filter.")
		})

		It("Should read each bare line from a value, a list, or an operator", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					key
					name
					created_at
					tags
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").ToContain(
				"/** key selects by key. */\n"+
					"  key: filter.setInputZ(z.uuid()).exactOptional(),",
				"name: filter.stringInputZ.exactOptional(),",
				"createdAt: filter.orderedInputZ(z.int64()).exactOptional(),",
				"tags: filter.containsInputZ(z.string()).exactOptional(),",
				"export type WhereInput = filter.Input<typeof inputs> & {\n"+
					"  and?: WhereInput[];\n"+
					"  or?: WhereInput[];\n"+
					"  not?: WhereInput;\n};",
				"const whereInputZ: z.ZodType<Where, WhereInput> = /* @__PURE__ */ "+
					"filter.whereInputZ(\n  inputs,\n  () => whereInputZ,\n);",
				"export interface RetrieveInputZ<O extends z.core.$ZodShape> extends "+
					"filter.FieldsInputZ<\n  TreeInputShape & Inputs & O,\n  "+
					"keyof (TreeInputShape & Inputs)\n> {}",
				"export const retrieveInputZ = <O extends z.core.$ZodShape>(\n"+
					"  options: O,\n): RetrieveInputZ<O> =>",
				"type InputsShape = typeof inputsShape;\ninterface Inputs extends "+
					"InputsShape {}\nconst inputs: Inputs = inputsShape;",
				"type TreeInputShape = ReturnType<typeof filter.treeInputShape<Where, "+
					"WhereInput>>;",
				"{ ...filter.treeInputShape(whereInputZ), ...inputs, ...options },",
				`["and", "or", "not", "key", "name", "createdAt", "tags"],`,
			)
		})

		It("Should read a key, a name, or a list of either as a shortcut", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					key
					name
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").ToContain(
				"export const shortcutZ = /* @__PURE__ */ filter.shortcutZ(z.uuid());",
			)
		})

		It(
			"Should order positions by a sorted field, then by key",
			func() {
				resp := MustGenerate(`
				import "schemas/x/filter"

				@ts output "client/ts/src/thing"

				Span struct {
					start int64
				}
				Thing struct {
					key        uuid   { @key }
					name       string { @index sorted }
					created_at int64  { @index sorted }
					span       Span   { @index sorted start }

					action Touch {
						at int64
					}

					@ts name "Payload"
				}
				Where filter Thing {
					key
				}
			`, "thing", loader, p)
				ExpectContent(resp, "where.gen.ts").ToContain(
					`import { compare, filter } from "@synnaxlabs/x";`,
					"const compareNumbers = (a: number | bigint, b: number | bigint): number =>",
					"const orderer = /* @__PURE__ */ filter.createOrderer(\n"+
						"  (record: Payload): Cursor => ({ key: record.key }),\n"+
						"  compare.uuids,",
					"    name: /* @__PURE__ */ filter.orderBy(\n"+
						"      (record: Payload): Cursor => ({ key: record.key, name: "+
						"record.name }),\n"+
						"      (cursor: Cursor) => cursor.name,\n"+
						"      compare.text,\n    ),",
					"(record: Payload): Cursor => ({ key: record.key, spanStart: "+
						"record.span.start }),",
					"      compareNumbers,\n",
					"span_start: /* @__PURE__ */ filter.orderBy(",
					"export const cursor: (record: Payload, order?: Order) => Cursor = "+
						"orderer.cursor;",
					"export const compareCursors: (a: Cursor, b: Cursor, order?: Order) => "+
						"number =\n  orderer.compareCursors;",
					`export const LIST_FIELDS: readonly string[] = ["key", "name", "created_at", `+
						`"span"];`,
				).
					ToNotContain("OrderField")
			},
		)

		It("Should order positions by an enum's members, then by text", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				@ts output "client/ts/src/thing"

				Level enum {
					low  = "low"
					high = "high"
				}
				Thing struct {
					key   uuid   { @key }
					level Level  {
						@index {
							sorted high low
							then name
						}
					}
					name  string { @index sorted }
				}
				Where filter Thing {
					key
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").ToContain(
				"    level: /* @__PURE__ */ filter.orderBy(\n" +
					"      (record: Thing): Cursor => ({ key: record.key, level: " +
					"record.level, name: record.name }),\n" +
					"      (cursor: Cursor) => cursor.level,\n" +
					"      compare.ranked([\"high\", \"low\"]),\n" +
					"      {\n" +
					"        field: \"name\",\n" +
					"        value: (cursor: Cursor) => cursor.name,\n" +
					"        compare: compare.text,\n" +
					"      },\n    ),",
			)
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

		It(
			"Should list a reference but not a field whose @ref sets only a direction",
			func() {
				resp := MustGenerate(`
				import "schemas/x/filter"

				@ts output "client/ts/src/thing"

				Thing struct {
					key     uuid   { @key }
					name    string { @index sorted }
					owner   uuid?  { @ref on_delete cascade }
					sources uuid[] { @ref direction read }

					action Touch {
						at int64
					}
				}
				Where filter Thing {
					key
				}
			`, "thing", loader, p)
				ExpectContent(resp, "where.gen.ts").ToContain(
					`export const LIST_FIELDS: readonly string[] = ["key", "name", "owner"];`,
				)
			},
		)

		It("Should order number keys by value", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				@ts output "client/ts/src/thing"

				Thing struct {
					key  uint32 { @key }
					name string { @index sorted }
				}
				Where filter Thing {
					key
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").ToContain(
				"const compareNumbers = ",
				"(record: Thing): Cursor => ({ key: record.key }),\n  compareNumbers,",
			)
		})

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

		It("Should take no shortcut for a free-text key", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				@ts output "client/ts/src/thing"

				Key = string
				Thing struct {
					key  Key    { @key }
					name string
				}
				Where filter Thing {
					key
					name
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
			)
		})

		It("Should read a typed line as its type, or a list from a value", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					key
					overlaps Span
					spans    Span[]
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").ToContain(
				"overlaps: spanZ.exactOptional(),",
				"spans: filter.listInputZ(spanZ).exactOptional(),",
				`import { Cursor, Payload, Where, spanZ } from "@/thing/types.gen";`,
			)
		})

		It("Should check a typed line of an operator in the Lines table", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					key
					builtIn filter.Bool
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").ToContain(
				`export type Lines = filter.Lines<Payload, Where, "builtIn">;`,
				"builtIn: filter.boolInputZ.exactOptional(),",
			)
		})

		It("Should pass the type argument of a typed operator line", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					key
					owners filter.Set<uuid>
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").
				ToContain("owners: filter.setInputZ(z.uuid()).exactOptional(),")
		})

		It("Should import a typed line's type from an ancestor as a namespace", func() {
			loader.Add("schemas/thing", `
				@ts output "client/ts/src/thing"

				Span struct {
					start int64
				}
			`)
			resp := MustGenerate(`
				import "schemas/x/filter"
				import "schemas/thing"

				@ts output "client/ts/src/thing/part"

				Part struct {
					key uuid { @key }

					@ts name "Payload"
				}

				Where filter Part {
					key
					overlaps thing.Span
				}
			`, "part", loader, p)
			ExpectContent(resp, "where.gen.ts").ToContain(
				`import * as thing from "@/thing/types.gen";`,
				"overlaps: thing.spanZ.exactOptional(),",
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

		It("Should skip a line omitted from TypeScript", func() {
			resp := MustGenerate(thing+`
				Where filter Thing {
					key
					overlaps Span { @ts omit }
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").ToNotContain("overlaps")
		})

		It("Should read bare lines from the response type", func() {
			resp := MustGenerate(`
				import "schemas/x/filter"

				@ts output "client/ts/src/thing"

				Thing struct {
					key  uuid   { @key }
					name string
				}
				Wire struct {
					key  uuid
					name string
				}
				Where filter Thing {
					name

					@response type Wire
				}
			`, "thing", loader, p)
			ExpectContent(resp, "where.gen.ts").
				ToContain(
					`import { Cursor, Where, Wire } from "@/thing/types.gen";`,
					`filter.createMatcher<Wire, Where, "name">({`,
					"name: filter.matchesString,",
				)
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

			It("Should check a bare line with the @ts type of its field", func() {
				resp := MustGenerate(counter+`
					Where filter Counter {
						serial
						label
						count
					}
				`, "counter", loader, p)
				ExpectContent(resp, "where.gen.ts").ToContain(
					"serial: filter.orderedInputZ(z.int().nonnegative()).exactOptional(),",
					"label: filter.orderedInputZ(z.string()).exactOptional(),",
					"count: filter.orderedInputZ(z.int64()).exactOptional(),",
				)
			})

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
