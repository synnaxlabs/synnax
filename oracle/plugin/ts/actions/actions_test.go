// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package actions_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/ts/actions"
	. "github.com/synnaxlabs/oracle/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

func TestTSActions(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Plugin TS Actions Suite", SuiteConfig())
}

var _ = Describe("TS Actions Plugin", func() {
	var (
		loader *MockFileLoader
		p      *actions.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = actions.New(actions.DefaultOptions())
	})

	Describe("Plugin Interface", func() {
		It("Should have correct name", func() {
			Expect(p.Name()).To(Equal("ts/actions"))
		})

		It("Should filter on ts domain", func() {
			Expect(p.Domains()).To(Equal([]string{"ts"}))
		})

		It("Should require ts/types", func() {
			Expect(p.Requires()).To(Equal([]string{"ts/types"}))
		})
	})

	Describe("Generate", func() {
		Context("structs without actions", func() {
			It("Should not emit an actions.gen.ts file", func() {
				source := `
					@ts output "client/ts/src/user"

					User struct {
						key  uuid
						name string
					}
				`
				resp := MustGenerate(source, "user", loader, p)
				for _, f := range resp.Files {
					Expect(f.Path).ToNot(HaveSuffix("actions.gen.ts"))
				}
			})
		})

		Context("two types with actions in one output", func() {
			It("Should return an error", func() {
				source := `
					@ts output "client/ts/src/counter"

					Counter struct {
						key uuid

						action Reset {}
					}

					Gauge struct {
						key uuid

						action Clear {}
					}
				`
				req := MustGenerateRequest(source, "counter", loader)
				Expect(p.Generate(req)).Error().To(MatchError(ContainSubstring(
					"client/ts/src/counter: only one type with actions is allowed per " +
						"output, found counter.Counter and counter.Gauge",
				)))
			})
		})

		Context("hand-written types", func() {
			It("Should not emit an actions.gen.ts file", func() {
				source := `
					@ts output "client/ts/src/counter"

					Counter struct {
						key uuid

						action Reset {
						}

						@ts hand
					}
				`
				resp := MustGenerate(source, "counter", loader, p)
				for _, f := range resp.Files {
					Expect(f.Path).ToNot(HaveSuffix("actions.gen.ts"))
				}
			})
		})

		Context("field-level omit", func() {
			It("Should leave an omitted field out of an action payload", func() {
				source := `
					@go output "core/pkg/service/counter"
					@ts output "client/ts/src/counter"

					Base struct {
						value  int32
						secret bytes { @ts omit }
					}

					Counter struct {
						key uuid

						action SetValue extends Base {
						}
					}
				`
				resp := MustGenerate(source, "counter", loader, p)
				ExpectContent(resp, "actions.gen.ts").
					ToContain("export const setValuePayloadZ = z.object({", "value").
					ToNotContain("secret")
			})
		})

		Context("payload defaults", func() {
			It("Should import the enum that a payload default names", func() {
				source := `
					@ts output "client/ts/src/counter"

					Mode enum {
						a = 1
						b = 2
					}

					Inner struct {
						mode Mode
					}

					Counter struct {
						key uuid

						action Set {
							mode  Mode  = b
							inner Inner = { mode = a }
						}
					}
				`
				resp := MustGenerate(source, "counter", loader, p)
				ExpectContent(resp, "actions.gen.ts").ToContain(
					`import { Counter, Mode, innerZ, keyZ, modeZ } from "@/counter/types.gen";`,
					"mode: modeZ.default(Mode.b)",
					"inner: innerZ.prefault({ mode: Mode.a })",
				)
			})
		})

		Context("generic aliases", func() {
			It("Should import the schema of the struct that the alias names", func() {
				source := `
					@ts output "client/ts/src/counter"

					Box struct<T> {
						value T
					}

					Boxed<T> = Box<T>

					Counter struct {
						key uuid

						action Set {
							boxed Boxed<int32>
						}
					}
				`
				resp := MustGenerate(source, "counter", loader, p)
				ExpectContent(resp, "actions.gen.ts").
					ToContain(
						`import { Counter, boxZ, keyZ } from "@/counter/types.gen";`,
						"boxed: boxZ(z.int32())",
					).
					ToNotContain("boxedZ")
			})
		})

		Context("unions with actions", func() {
			It("Should emit actions whose handlers take the union", func() {
				source := `
					@ts output "client/ts/src/shape"

					Base struct {
						key  uuid
						name string
					}

					Shape union on type extends Base {
						circle {
							radius float64
						}
						square {}

						action Rename {
							name string
						}
					}
				`
				resp := MustGenerate(source, "shape", loader, p)
				ExpectContent(resp, "actions.gen.ts").ToContain(
					"export const renamePayloadZ = z.object({",
					`| { type: "rename"; rename: RenamePayload }`,
					"rename: (state: Draft<Shape>, payload: RenamePayload) => HandlerResult;",
					"actions.createReduceAll<Shape, Action>((state, action) =>",
				)
			})

			It("Should leave an omitted field out of a union action payload", func() {
				source := `
					@ts output "client/ts/src/shape"

					Shape union on type {
						circle {}

						action Rename {
							name   string
							secret bytes { @ts omit }
						}
					}
				`
				resp := MustGenerate(source, "shape", loader, p)
				ExpectContent(resp, "actions.gen.ts").
					ToContain("export const renamePayloadZ = z.object({", "name").
					ToNotContain("secret")
			})
		})

		Context("structs with actions", func() {
			It(
				"Should emit a discriminated-union codec with HandlerResult/ReduceAllResult aliases and a createReduceAll wrapper delegating to @/actions",
				func() {
					source := `
					@ts output "client/ts/src/counter"

					Counter struct {
						key   uuid
						value int32

						action SetValue {
							value int32
						}

						action Increment {
						}
					}
				`
					resp := MustGenerate(source, "counter", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToContain(
							"// Code generated by Oracle. DO NOT EDIT.",
							`import { actions } from "@/actions";`,
							"export const setValuePayloadZ = z.object({",
							"export type SetValuePayload",
							"export const incrementPayloadZ = z.object({",
							"export type IncrementPayload",
							"export type Action =",
							`| { type: "set_value"; setValue: SetValuePayload }`,
							`| { type: "increment"; increment: IncrementPayload }`,
							"export const actionZ: z.ZodType<Action> = z.discriminatedUnion(\"type\", [",
							"z.literal(\"set_value\")",
							"z.literal(\"increment\")",
							`const build = actions.createBuilder("counter", actionZ);`,
							"export const setValue: (payload: z.input<typeof setValuePayloadZ>) => "+
								`Action = /* @__PURE__ */ build("set_value", "setValue");`,
							"export const increment: (payload: z.input<typeof incrementPayloadZ>) => "+
								`Action = /* @__PURE__ */ build("increment", "increment");`,
							"export type HandlerResult = actions.HandlerResult<Action>;",
							"export type ReduceAllResult = actions.ReduceAllResult<Counter, Action>;",
							"export interface Handlers {",
							"setValue: (state: Draft<Counter>, payload: SetValuePayload) => HandlerResult;",
							"increment: (state: Draft<Counter>, payload: IncrementPayload) => HandlerResult;",
							"export const createReduceAll = (handlers: Handlers) =>",
							"actions.createReduceAll<Counter, Action>((state, action) =>",
							"case \"set_value\":",
							"return handlers.setValue(state, action.setValue);",
							"case \"increment\":",
							"return handlers.increment(state, action.increment);",
						)
				},
			)

			It(
				"Should name the state type and payload references by their TS names",
				func() {
					source := `
					@ts output "client/ts/src/counter"

					Counter struct {
						key uuid

						action Create {
							counter Counter
						}

						@ts name "Payload"
					}
				`
					resp := MustGenerate(source, "counter", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToContain(
							`import { Payload, keyZ, payloadZ } from "@/counter/types.gen";`,
							"counter: payloadZ,",
							"export type ReduceAllResult = actions.ReduceAllResult<Payload, Action>;",
							"create: (state: Draft<Payload>, payload: CreatePayload) => HandlerResult;",
						).
						ToNotContain("counterZ", "Draft<Counter>")
				},
			)

			It(
				"Should flatten fields from an extended struct into the action payload",
				func() {
					source := `
					@ts output "client/ts/src/counter"

					Named struct {
						name string
					}

					Counter struct {
						key uuid

						action Rename extends Named {
							force int32
						}
					}
				`
					resp := MustGenerate(source, "counter", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToContain(
							"export const renamePayloadZ = z.object({",
							"name: z.string()",
							"force: z.int32()",
						)
				},
			)

			It(
				"Should emit scopedActionZ, dispatchReqZ, and dispatchResZ bound to actionZ",
				func() {
					source := `
					@ts output "client/ts/src/counter"

					Counter struct {
						key uuid

						action Tick {
						}
					}
				`
					resp := MustGenerate(source, "counter", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToContain(
							`import { Counter, keyZ } from "@/counter/types.gen";`,
							"export const scopedActionZ = actions.scopedZ(keyZ, actionZ);",
							"export const dispatchReqZ = actions.dispatchReqZ(keyZ, actionZ);",
							"export const dispatchResZ = actions.dispatchResZ(actionZ);",
						)
				},
			)

			It(
				"Should bind scopedActionZ and dispatchReqZ to a retrieve key override",
				func() {
					source := `
					@ts output "client/ts/src/counter"

					Counter struct {
						name string

						action Tick {
						}

						@retrieve key "string"
					}
				`
					resp := MustGenerate(source, "counter", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToContain(
							`import { Counter } from "@/counter/types.gen";`,
							"export const scopedActionZ = actions.scopedZ(z.string(), actionZ);",
							"export const dispatchReqZ = actions.dispatchReqZ(z.string(), actionZ);",
						)
				},
			)

			It(
				"Should import a retrieve key that names a type in the same output",
				func() {
					source := `
					@ts output "client/ts/src/counter"

					Key uint32

					Counter struct {
						key Key

						action Tick {
						}

						@retrieve key "Key"
					}
				`
					resp := MustGenerate(source, "counter", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToContain(
							`import { Counter, keyZ } from "@/counter/types.gen";`,
							"export const scopedActionZ = actions.scopedZ(keyZ, actionZ);",
						)
				},
			)

			It(
				"Should lowercase a multi-word type name in parse-error labels",
				func() {
					source := `
					@ts output "client/ts/src/lineplot"

					LinePlot struct {
						key uuid

						action Rename {
							name string
						}
					}
				`
					resp := MustGenerate(source, "lineplot", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToContain(`actions.createBuilder("line plot", actionZ);`)
				},
			)

			It(
				"Should keep a proper-noun type name unchanged in parse-error labels",
				func() {
					source := `
					@ts output "client/ts/src/arc"

					Arc struct {
						key uuid

						action Rename {
							name string
						}
					}
				`
					resp := MustGenerate(source, "arc", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToContain(`actions.createBuilder("Arc", actionZ);`)
				},
			)

			It(
				"Should not emit the inlined HandlerResult/ReduceAllResult interfaces or open-coded produce loop",
				func() {
					source := `
					@ts output "client/ts/src/counter"

					Counter struct {
						key uuid

						action Tick {
						}
					}
				`
					resp := MustGenerate(source, "counter", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToNotContain(
							"export interface HandlerResult {",
							"export interface ReduceAllResult {",
							"produce",
							"targetsSet",
						)
				},
			)

			It(
				"Should not emit a single-action createReducer factory",
				func() {
					source := `
					@ts output "client/ts/src/counter"

					Counter struct {
						key   uuid

						action Tick {
						}
					}
				`
					resp := MustGenerate(source, "counter", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToNotContain("export const createReducer")
				},
			)

			It(
				"Should snake_case action types and camelCase handler/constructor names",
				func() {
					source := `
					@ts output "client/ts/src/board"

					Board struct {
						key uuid

						action SetNodePosition {
							key string
						}
					}
				`
					resp := MustGenerate(source, "board", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToContain(
							"export const setNodePosition",
							"setNodePosition: (state: Draft<Board>, payload: SetNodePositionPayload) => HandlerResult;",
							"return handlers.setNodePosition(state, action.setNodePosition);",
							"z.literal(\"set_node_position\")",
						)
				},
			)

			It(
				"Should not import handler functions from any sibling module",
				func() {
					source := `
					@ts output "client/ts/src/widget"

					Widget struct {
						key uuid

						action Toggle {
						}
					}
				`
					resp := MustGenerate(source, "widget", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToNotContain(
							"handleToggle",
							`from "@/widget/actions"`,
						)
				},
			)

			It(
				"Should import the target type from the sibling types.gen module",
				func() {
					source := `
					@ts output "client/ts/src/widget"

					Widget struct {
						key uuid

						action Toggle {
						}
					}
				`
					resp := MustGenerate(source, "widget", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToContain(
							"Widget",
							`from "@/widget/types.gen"`,
						)
				},
			)

			It(
				"Should import Zod as a namespace",
				func() {
					source := `
					@ts output "client/ts/src/board"

					Board struct {
						key uuid

						action Rename {
							name string
						}
					}
				`
					resp := MustGenerate(source, "board", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToContain(`import * as z from "zod";`).
						ToNotContain(`import {  } from "zod";`, `import { z } from "zod";`)
				},
			)

			It(
				"Should add zod imports for action field types in the same namespace",
				func() {
					source := `
					@ts output "client/ts/src/board"

					Tile struct {
						key   string
						value int32
					}

					Board struct {
						key uuid

						action AddTile {
							tile Tile
						}
					}
				`
					resp := MustGenerate(source, "board", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToContain("tileZ", `from "@/board/types.gen"`)
				},
			)

			It(
				"Should alias the zod schema and type of an action alias",
				func() {
					loader.Add("schemas/patch", `
						@ts output "x/ts/src/patch"

						Set struct {
							path string[]

							@doc value "replaces the value at a path."
						}
					`)
					source := `
					import "schemas/patch"

					@ts output "client/ts/src/board"

					Board struct {
						key uuid

						action Set = patch.Set
					}
				`
					resp := MustGenerate(source, "board", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToContain(
							`import { patch } from "@synnaxlabs/x";`,
							"/** Set replaces the value at a path. */\n"+
								"export const setPayloadZ = patch.setZ;",
							"export type SetPayload = patch.Set;",
							`z.object({ type: z.literal("set"), set: setPayloadZ }),`,
							"set: (state: Draft<Board>, payload: SetPayload) => HandlerResult;",
						).
						ToNotContain("export const setPayloadZ = z.object(")
				},
			)

			It(
				"Should write the own doc of an action alias",
				func() {
					loader.Add("schemas/patch", `
						@ts output "x/ts/src/patch"

						Set struct {
							path string[]

							@doc value "replaces the value at a path."
						}
					`)
					source := `
					import "schemas/patch"

					@ts output "client/ts/src/board"

					Board struct {
						key uuid

						action Set = patch.Set {
							@doc value "replaces the value at a path in the board."
						}
					}
				`
					resp := MustGenerate(source, "board", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToContain(
							"/** Set replaces the value at a path in the board. */\n" +
								"export const setPayloadZ = patch.setZ;",
						).
						ToNotContain("/** Set replaces the value at a path. */")
				},
			)

			It(
				"Should recurse through type args when collecting same-namespace zod imports",
				func() {
					source := `
					@ts output "client/ts/src/board"

					Tile struct {
						key   string
						value int32
					}

					Board struct {
						key uuid

						action AddTiles {
							tiles Tile[]
						}
					}
				`
					resp := MustGenerate(source, "board", loader, p)
					ExpectContent(resp, "actions.gen.ts").
						ToContain("tileZ", `from "@/board/types.gen"`)
				},
			)
		})
	})
})

var _ = ShouldNotLeakGoroutinesPerSpec()
