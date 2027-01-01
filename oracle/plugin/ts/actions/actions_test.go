// Copyright 2027 Synnax Labs, Inc.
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

	DescribePlugin(
		actions.New(actions.DefaultOptions()),
		"ts/actions",
		[]string{"ts"},
		[]string{"ts/types"},
	)

	DescribeTable("Golden files", func(dir string) {
		ExpectGolden(dir, p)
	}, GoldenCases("testdata"))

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

		Context("two modules with one name", func() {
			BeforeEach(func() {
				add := func(path, output, typ string) {
					loader.Add(path, `
						@ts output "`+output+`"

						`+typ+` struct {
							name string
						}
					`)
				}
				add("schemas/x/color", "x/ts/src/color", "Shade")
				add("schemas/synnax/color", "client/ts/src/color", "Kind")
				add("schemas/synnax/actions", "client/ts/src/symbol/actions", "Kind")
			})

			It("Should import each under its own name", func() {
				resp := MustGenerate(`
					import "schemas/x/color"
					import "schemas/synnax/color"

					@ts output "client/ts/src/look"

					Look struct {
						key uuid

						action SetFill {
							fill color.Kind
						}
						action SetShade {
							shade color.Shade
						}
					}
				`, "look", loader, p)
				ExpectContent(resp, "actions.gen.ts").ToContain(
					`import { color as xcolor } from "@synnaxlabs/x";`,
					`import { color } from "@/color";`,
					"fill: color.kindZ,",
					"shade: xcolor.shadeZ,",
				)
			})

			It("Should keep the name of the module that the template uses", func() {
				resp := MustGenerate(`
					import "schemas/synnax/actions"

					@ts output "client/ts/src/look"

					Look struct {
						key uuid

						action SetKind {
							kind actions.Kind
						}
					}
				`, "look", loader, p)
				ExpectContent(resp, "actions.gen.ts").ToContain(
					`import { actions } from "@/actions";`,
					`import { actions as actionsactions } from "@/symbol/actions";`,
					"kind: actionsactions.kindZ,",
					"const build = actions.createBuilder(",
				)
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

		Context("structs with actions", func() {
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
		})
	})
})

var _ = ShouldNotLeakGoroutinesPerSpec()
