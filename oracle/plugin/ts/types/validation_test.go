// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/ts/types"
	. "github.com/synnaxlabs/oracle/testutil"
)

var _ = Describe("Validation Rules", func() {
	var (
		loader *MockFileLoader
		p      *types.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader()
		p = types.New(types.DefaultOptions())
	})

	It(
		"Should emit regex with custom message when pattern provides one",
		func() {
			source := `
			@ts output "out"

			Item struct {
				slug string @validate {
					pattern "^[a-z]+$" "must be lowercase letters"
				}
			}
		`
			resp := MustGenerate(source, "item", loader, p)
			ExpectContent(resp, "types.gen.ts").
				ToContain(`.regex(/^[a-z]+$/u, "must be lowercase letters")`)
		},
	)

	It("Should emit regex without message for pattern only", func() {
		source := `
			@ts output "out"

			Item struct {
				slug string @validate {
					pattern "^[a-z]+$"
				}
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(`.regex(/^[a-z]+$/u)`)
	})

	It(
		"Should write bigint literals for the defaults and rules of int64 fields",
		func() {
			resp := MustGenerate(`
			@ts output "out"

			Counter struct {
				count int64 = 5
				steps uint64[] = [1, 2]
				limit uint64 @validate {
					required
					min 1
					max 10
				}
				shown uint64 = 3 { @ts type "number" }
			}
		`, "counter", loader, p)
			ExpectContent(resp, "types.gen.ts").ToContain(
				"count: z.int64().default(5n),",
				"steps: z.uint64().array().default([1n, 2n]),",
				`limit: z.uint64().refine((v) => v !== 0n, "Limit is required").min(1n).max(10n),`,
				"shown: z.int().nonnegative().default(3),",
			)
		},
	)

	It(
		"Should write the tuple default of a fixed-size array with its ts type override",
		func() {
			resp := MustGenerate(`
			@ts output "out"

			Counter struct {
				shown uint64[2] = [1, 1] { @ts type "number" }
				wide int32[2] = [1, 1] { @ts type "int64" }
			}
		`, "counter", loader, p)
			ExpectContent(resp, "types.gen.ts").ToContain(
				"shown: z.tuple([z.int().nonnegative(), z.int().nonnegative()]).default([1, 1]),",
				"wide: z.tuple([z.int64(), z.int64()]).default([1n, 1n]),",
			)
		},
	)

	It(
		"Should write string literals for the int defaults of a type over a string override",
		func() {
			resp := MustGenerate(`
			@ts output "out"

			Inner uint32 { @ts type "string" }
			Outer Inner

			Counter struct {
				outer Outer = 3
				outers Outer[] = [1, 2]
			}
		`, "counter", loader, p)
			ExpectContent(resp, "types.gen.ts").ToContain(
				`outer: outerZ.default("3"),`,
				`outers: outerZ.array().default(["1", "2"]),`,
			)
		},
	)

	It(
		"Should write the list default of a list with its ts type override",
		func() {
			resp := MustGenerate(`
			@ts output "out"

			Counter struct {
				shown uint64[] = [1, 2] { @ts type "number" }
			}
		`, "counter", loader, p)
			ExpectContent(resp, "types.gen.ts").ToContain(
				"shown: z.int().nonnegative().array().default([1, 2]),",
			)
		},
	)

	It(
		"Should write bigint literals for the gt and multiple_of bounds of int64",
		func() {
			resp := MustGenerate(`
			@ts output "out"

			Counter struct {
				count int64 @validate {
					gt          0
					multiple_of 4
				}
			}
		`, "counter", loader, p)
			ExpectContent(resp, "types.gen.ts").
				ToContain("count: z.int64().gt(0n).multipleOf(4n),")
		},
	)

	It(
		"Should write bigint literals for the int64 members of a struct default",
		func() {
			resp := MustGenerate(`
			@ts output "out"

			Inner struct {
				count int64
				shown int64 { @ts type "number" }
			}

			Outer struct {
				inner Inner = { count = 5, shown = 6 }
			}
		`, "outer", loader, p)
			ExpectContent(resp, "types.gen.ts").
				ToContain("inner: innerZ.prefault({ count: 5n, shown: 6 }),")
		},
	)

	It(
		"Should prefault an array default that holds struct literals",
		func() {
			resp := MustGenerate(`
			@ts output "out"

			Tab struct {
				name string
				size int64 = 5
			}

			Panel struct {
				tabs  Tab[]    = [{ name = "a" }]
				names string[] = ["a"]
			}
		`, "panel", loader, p)
			ExpectContent(resp, "types.gen.ts").
				ToContain(
					`tabs: tabZ.array().prefault([{ name: "a" }]),`,
					`names: z.string().array().default(["a"]),`,
				)
		},
	)

	It(
		"Should type a fixed-size array default that holds struct literals as a prefault",
		func() {
			resp := MustGenerate(`
			@ts output "out"

			Panel struct<K = string> {
				key  K
				pair Tab[2] = [{ name = "a" }, { name = "b" }]
			}

			Tab struct {
				name  string
				size  int64 = 5
				panel Panel?
			}
		`, "panel", loader, p)
			ExpectContent(resp, "types.gen.ts").ToContain(
				"get pair(): z.ZodPrefault<z.ZodTuple<[typeof tabZ, typeof tabZ]>> {",
				`return z.tuple([tabZ, tabZ]).prefault([{ name: "a" }, { name: "b" }]);`,
			)
		},
	)

	It(
		"Should write number literals for an int64 type with a ts type override",
		func() {
			resp := MustGenerate(`
			@ts output "out"

			Count uint64 {
				@ts type "number"
			}

			Counter struct {
				count Count = 5 @validate { min 1 }
			}
		`, "counter", loader, p)
			ExpectContent(resp, "types.gen.ts").ToContain(".min(1).default(5)")
		},
	)

	It("Should write bigint literals for a ts type override to int64", func() {
		resp := MustGenerate(`
			@ts output "out"

			Count int32 {
				@ts type "uint64"
			}

			Counter struct {
				count Count = 5 @validate { min 1 }
				n     int32 = 7 {
					@ts type "int64"
					@validate max 9
				}
			}
		`, "counter", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			".min(1n).default(5n)",
			"n: z.int64().max(9n).default(7n),",
		)
	})

	DescribeTable(
		"Should escape each character that would end the regex literal",
		func(field, expected string) {
			resp := MustGenerate(`
			@ts output "out"

			Item struct {
				`+field+`
			}
		`, "item", loader, p)
			ExpectContent(resp, "types.gen.ts").ToContain(expected)
		},
		Entry(
			"optional field",
			`path string? @validate { pattern "^a/b$" }`,
			`.regex(/^a\/b$/u)`,
		),
		Entry(
			"pattern with a message",
			`path string? @validate { pattern "^[/]a/b$" "must be a path" }`,
			`.regex(/^[\/]a\/b$/u, "must be a path")`,
		),
		Entry(
			"required field",
			"path string @validate {\n required\n pattern \"^a/b$\"\n}",
			`.refine((v) => /^a\/b$/u.test(v)`,
		),
		Entry(
			"slash that the pattern already escapes",
			`path string? @validate { pattern "^a\\/b$" }`,
			`.regex(/^a\/b$/u)`,
		),
		Entry(
			"line feed and carriage return",
			`path string? @validate { pattern "^a\nb[\r]$" }`,
			`.regex(/^a\nb[\r]$/u)`,
		),
	)

	It("Should emit a TypeScript pattern in place of the portable one", func() {
		resp := MustGenerate(`
			@ts output "out"

			Name = string { @ts validate pattern "^\\p{L}+$" "letters only" }

			Item struct {
				slug string? {
					@ts validate pattern "^[^\\p{Z}\u200C/]+$"
					@py validate pattern "^py$"
				}
				name Name
			}
		`, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			`.regex(/^[^\p{Z}\u{200C}\/]+$/u)`,
			`.regex(/^\p{L}+$/u, "letters only")`,
		).ToNotContain("^py$")
	})

	It("Should emit a TypeScript pattern of a type with a ts type override", func() {
		resp := MustGenerate(`
			@ts output "out"

			Base string { @ts validate pattern "^\\p{L}+$" }
			Name Base { @ts type "string" }
		`, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(`.regex(/^\p{L}+$/u)`)
	})

	It("Should leave a base's pattern to the schema of a hand-written type", func() {
		resp := MustGenerate(`
			@ts output "out"

			Base = string { @ts validate pattern "^\\p{L}+$" }
			Name Base {
				@ts hand
				@ts include "out/name"
			}

			Item struct { name Name }
		`, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(`.regex(/^\p{L}+$/u)`, "name: nameZ,")
	})

	It("Should restate a field that changes its TypeScript pattern", func() {
		resp := MustGenerate(`
			@ts output "out"

			Parent struct {
				name string { @ts validate pattern "^a" }
			}

			Child struct extends Parent {
				name string? { @ts validate pattern "^ab" }
			}
		`, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(`.regex(/^ab/u)`)
	})

	It("Should emit min/max for number fields", func() {
		source := `
			@ts output "out"

			Range struct {
				low  int32 @validate { min 0 }
				high int32 @validate { max 100 }
			}
		`
		resp := MustGenerate(source, "range", loader, p)
		content := MustContentOf(resp, "types.gen.ts")
		Expect(content).To(ContainSubstring(".min(0)"))
		Expect(content).To(ContainSubstring(".max(100)"))
	})

	It("Should check a lower bound on a type that parses a string", func() {
		source := `
			@ts output "out"

			Key uint32 {
				@ts to_number
			}

			Plot struct {
				x Key? @validate { min 1 }
			}
		`
		resp := MustGenerate(source, "plot", loader, p)
		content := MustContentOf(resp, "types.gen.ts")
		Expect(content).To(ContainSubstring("x: keyZ.check(z.gte(1)).optional()"))
		Expect(content).ToNot(ContainSubstring("keyZ.min("))
	})

	It("Should check every bound on a type that parses a string", func() {
		source := `
			@ts output "out"

			Key uint32 {
				@ts to_number
			}

			Plot struct {
				x Key @validate {
					min 1
					max 100
					multiple_of 2
				}
				y Key? @validate { gt 0 }
			}
		`
		resp := MustGenerate(source, "plot", loader, p)
		content := MustContentOf(resp, "types.gen.ts")
		Expect(content).To(ContainSubstring(
			"x: keyZ.check(z.gte(1), z.lte(100), z.multipleOf(2))",
		))
		Expect(content).To(ContainSubstring("y: keyZ.check(z.gt(0)).optional()"))
		for _, method := range []string{".min(", ".gt(", ".max(", ".multipleOf("} {
			Expect(content).ToNot(ContainSubstring("keyZ" + method))
		}
	})

	It("Should emit float min/max for float fields", func() {
		source := `
			@ts output "out"

			Range struct {
				low  float64 @validate { min 0.5 }
				high float64 @validate { max 99.5 }
			}
		`
		resp := MustGenerate(source, "range", loader, p)
		content := MustContentOf(resp, "types.gen.ts")
		Expect(content).To(ContainSubstring(".min(0.500000)"))
		Expect(content).To(ContainSubstring(".max(99.500000)"))
	})

	It("Should keep precision of small float bounds", func() {
		source := `
			@ts output "out"

			Range struct {
				low  float64 @validate { min 0.0000001 }
				high float64 @validate { max 0.0000001 }
			}
		`
		resp := MustGenerate(source, "range", loader, p)
		content := MustContentOf(resp, "types.gen.ts")
		Expect(content).To(ContainSubstring(".min(1e-07)"))
		Expect(content).To(ContainSubstring(".max(1e-07)"))
	})

	It("Should emit gt for number fields", func() {
		source := `
			@ts output "out"

			Wave struct {
				cycles    int32 @validate { gt 0 }
				frequency float64 @validate { gt 0.5 }
			}
		`
		resp := MustGenerate(source, "wave", loader, p)
		content := MustContentOf(resp, "types.gen.ts")
		Expect(content).To(ContainSubstring(".gt(0)"))
		Expect(content).To(ContainSubstring(".gt(0.500000)"))
		Expect(content).ToNot(ContainSubstring(".min("))
	})

	It("Should emit string default", func() {
		source := `
			@ts output "out"

			Item struct {
				name string = "untitled"
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(`.default("untitled")`)
	})

	It(
		"Should emit supplementary-plane characters as surrogate pairs, not \\U",
		func() {
			source := `
			@ts output "out"

			Item struct {
				name string = "a😀b"
			}
		`
			resp := MustGenerate(source, "item", loader, p)
			content := MustContentOf(resp, "types.gen.ts")
			Expect(content).To(ContainSubstring("\\uD83D\\uDE00"))
			Expect(content).ToNot(ContainSubstring("\\U"))
		},
	)

	It("Should emit int default", func() {
		source := `
			@ts output "out"

			Item struct {
				count int32 = 5
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(`.default(5)`)
	})

	It("Should emit float default", func() {
		source := `
			@ts output "out"

			Item struct {
				ratio float64 = 1.5
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(`.default(1.500000)`)
	})

	It("Should emit a small float default without truncating it", func() {
		source := `
			@ts output "out"

			Item struct {
				tolerance float64 = 0.0000001
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(`.default(1e-07)`)
	})

	It("Should emit bool default", func() {
		source := `
			@ts output "out"

			Item struct {
				active bool = false
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(`.default(false)`)
	})

	It(
		"Should emit id.create() default for string keys with create ident",
		func() {
			source := `
			@ts output "out"

			Item struct {
				key string = create
			}
		`
			resp := MustGenerate(source, "item", loader, p)
			ExpectContent(resp, "types.gen.ts").
				ToContain(`.default(id.create)`)
		},
	)

	It(
		"Should emit uuid.create() default for uuid keys with create ident",
		func() {
			source := `
			@ts output "out"

			Item struct {
				key uuid = create
			}
		`
			resp := MustGenerate(source, "item", loader, p)
			ExpectContent(resp, "types.gen.ts").
				ToContain(`.default(uuid.create)`)
		},
	)

	It(
		"Should default an empty array default to (() => []), not a misplaced element default",
		func() {
			source := `
			@ts output "out"

			Item struct {
				vals float64[] = []
			}
		`
			resp := MustGenerate(source, "item", loader, p)
			content := MustContentOf(resp, "types.gen.ts")
			Expect(
				content,
			).To(ContainSubstring(`vals: z.number().array().default(() => []),`))
			Expect(content).ToNot(ContainSubstring(`z.number().default`))
		},
	)

	It(
		"Should apply a populated array default to the wrapped array, not the element",
		func() {
			source := `
			@ts output "out"

			Item struct {
				vals float64[] = [1.5, 2.5]
			}
		`
			resp := MustGenerate(source, "item", loader, p)
			content := MustContentOf(resp, "types.gen.ts")
			Expect(
				content,
			).To(ContainSubstring(`vals: z.number().array().default([1.500000, 2.500000]),`))
			Expect(content).ToNot(ContainSubstring(`z.number().default`))
		},
	)

	It("Should apply an array default through an alias", func() {
		source := `
			@ts output "out"

			Level enum {
				low  = "low"
				high = "high"
			}

			Levels = Level[]

			Item struct {
				levels Levels = [high]
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		content := MustContentOf(resp, "types.gen.ts")
		Expect(content).To(ContainSubstring(`levels: levelsZ.default(["high"]),`))
	})

	It("Should emit a struct default as a typed object literal", func() {
		source := `
			@ts output "out"

			Level enum {
				low  = "low"
				high = "high"
			}

			Point struct {
				x     int32
				y     int32
				level Level
			}

			Item struct {
				p Point = { x = 1, y = 2, level = LevelHigh }
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		content := MustContentOf(resp, "types.gen.ts")
		Expect(
			content,
		).To(ContainSubstring(`p: pointZ.prefault({ x: 1, y: 2, level: "high" }),`))
	})

	It(
		"Should emit nested struct and array values in a struct default",
		func() {
			source := `
			@ts output "out"

			Inner struct {
				tags string[]
			}

			Mid struct {
				inner Inner
			}

			Item struct {
				m Mid = { inner = { tags = ["a", "b"] } }
			}
		`
			resp := MustGenerate(source, "item", loader, p)
			content := MustContentOf(resp, "types.gen.ts")
			Expect(
				content,
			).To(ContainSubstring(`m: midZ.prefault({ inner: { tags: ["a", "b"] } }),`))
		},
	)

	It(
		"Should bind a generic struct's type arguments in a struct default",
		func() {
			source := `
			@ts output "out"

			Level enum {
				low  = "low"
				high = "high"
			}

			Box struct<T> {
				value T
			}

			Item struct {
				b Box<Level> = { value = high }
			}
		`
			resp := MustGenerate(source, "item", loader, p)
			Expect(MustContentOf(resp, "types.gen.ts")).To(
				ContainSubstring(`b: boxZ(levelZ).prefault({ value: "high" }),`),
			)
		},
	)

	It(
		"Should emit .prefault() for a struct override in an extending input struct, not .partial()",
		func() {
			source := `
			@ts output "out"

			Title struct {
				level   int32
				visible bool
			}

			Plot struct {
				key   string
				title Title
			}

			NewPlot struct extends Plot {
				title Title = { level = 1, visible = false }
				@ts use_input
			}
		`
			resp := MustGenerate(source, "item", loader, p)
			content := MustContentOf(resp, "types.gen.ts")
			Expect(
				content,
			).To(ContainSubstring(`titleZ.prefault({ level: 1, visible: false })`))
			Expect(content).ToNot(ContainSubstring(`.partial({ title: true })`))
		},
	)

	It(
		"Should resolve enum-extends variants and generics in a nested struct default via typeless override",
		func() {
			source := `
			@ts output "out"

			XAxisKey enum {
				x1 = "x1"
				x2 = "x2"
			}

			YAxisKey enum {
				y1 = "y1"
			}

			AxisKey enum extends XAxisKey, YAxisKey {}

			Bounds struct<T extends numeric = float64> {
				lower T
				upper T
			}

			Axis struct {
				key          AxisKey
				bounds       Bounds
				tick_spacing float64
			}

			Axes struct {
				x1 Axis
				y1 Axis
			}

			Plot struct {
				axes Axes
			}

			NewPlot struct extends Plot {
				axes = {
					x1 = { key = AxisKeyX1, bounds = { lower = 0, upper = 0 }, tick_spacing = 75 },
					y1 = { key = AxisKeyY1, bounds = { lower = 0, upper = 0 }, tick_spacing = 75 }
				}
				@ts use_input
			}
		`
			resp := MustGenerate(source, "item", loader, p)
			content := MustContentOf(resp, "types.gen.ts")
			Expect(
				content,
			).To(ContainSubstring(`axesZ.prefault({ x1: { key: "x1", bounds: { lower: 0, upper: 0 }, tickSpacing: 75 }, y1: { key: "y1", bounds: { lower: 0, upper: 0 }, tickSpacing: 75 } })`))
		},
	)

	It("Should emit min/max length for string fields", func() {
		source := `
			@ts output "out"

			Item struct {
				name string @validate {
					min_length 1
					max_length 64
				}
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		content := MustContentOf(resp, "types.gen.ts")
		Expect(
			content,
		).To(ContainSubstring(`name: z.string().min(1, "Name is required").check(zod.maxLength(64, { label: "Name", when: zod.filled }))`))
		Expect(content).To(ContainSubstring(`import { zod } from "@synnaxlabs/x"`))
	})

	It("Should check a minimum length above 1 in code points", func() {
		source := `
			@ts output "out"

			Item struct {
				name string @validate { min_length 2 }
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(
			resp,
			"types.gen.ts",
		).ToContain(`.check(zod.minLength(2, { label: "Name" }))`)
	})

	It("Should check the decoded byte count of a bytes field", func() {
		source := `
			@ts output "out"

			Item struct {
				data bytes {
					@validate {
						min_length 1
						max_length 64
					}
				}
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			`data: binary.bytesZ.check(zod.minBytes(1, { label: "Data" })).check(zod.maxBytes(64, { label: "Data" }))`,
			`import { binary, zod } from "@synnaxlabs/x"`,
		)
	})

	It("Should refuse the nil UUID for a required UUID", func() {
		source := `
			@ts output "out"

			Item struct {
				owner uuid @validate { required }
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			`owner: z.uuid().min(1, "Owner is required").refine((v) => v !== "00000000-0000-0000-0000-000000000000", "Owner is required")`,
		)
	})

	It("Should not refuse the nil UUID for a key or an optional UUID", func() {
		source := `
			@ts output "out"

			Item struct {
				key uuid @key @validate { required }
				parent uuid?
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToNotContain("00000000-0000")
	})

	It("Should refuse the nil UUID for a present optional UUID with non_nil", func() {
		source := `
			@ts output "out"

			Item struct {
				parent uuid? @validate { non_nil }
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			`parent: z.uuid().refine((v) => v !== "00000000-0000-0000-0000-000000000000", "Parent must not be the nil UUID").optional()`,
		)
	})

	It("Should bound a string by its UTF-8 byte count", func() {
		source := `
			@ts output "out"

			Item struct {
				node string @validate { max_bytes 4096 }
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(`node: z.string().check(zod.maxUTF8Bytes(4096, { label: "Node" }))`)
	})

	It("Should check a multiple_of step on a number", func() {
		source := `
			@ts output "out"

			Item struct {
				count int32 @validate { multiple_of 4 }
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			`.multipleOf(4)`,
		)
	})

	It("Should check a unique key on a list", func() {
		source := `
			@ts output "out"

			Read struct {
				channel_key uint32
			}

			Item struct {
				reads Read[] @validate { unique channel_key }
				optional_reads Read[]? @validate { unique channel_key }
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		check := `.array().check(zod.uniqueBy<Read, "channelKey">("channelKey", () => "must be unique"))`
		ExpectContent(resp, "types.gen.ts").ToContain(
			`reads: readZ`+check+`.default(() => [])`,
			`optionalReads: zod.nullToUndefined(readZ`+check+`)`,
		)
	})

	It("Should check each unique rule of a list", func() {
		source := `
			@ts output "out"

			Read struct {
				key         string
				channel_key uint32
			}

			Item struct {
				reads Read[] {
					@validate unique channel_key
					@validate unique key
				}
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			`reads: readZ.array()` +
				`.check(zod.uniqueBy<Read, "channelKey">("channelKey", () => "must be unique"))` +
				`.check(zod.uniqueBy<Read, "key">("key", () => "must be unique"))`,
		)
	})

	It("Should check a list length and increasing items", func() {
		source := `
			@ts output "out"

			Point struct {
				pre_scaled float64
			}

			Item struct {
				points Point[] {
					@validate min_length 2
					@validate increasing pre_scaled
				}
				coeffs float64[] {
					@validate min_length 1
					@validate increasing
				}
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			`points: pointZ.array().min(2, "Points must hold at least 2 items")`+
				`.check(zod.increasing((item: Point) => item.preScaled, "preScaled")),`,
			`.array().min(1, "Coeffs is required")`+
				`.check(zod.increasing((item: number) => item)),`,
		)
	})

	It("Should keep a length check chainable with a default", func() {
		source := `
			@ts output "out"

			Item struct {
				name string = "x" @validate { max_length 64 }
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(`z.string().check(zod.maxLength(64, { label: "Name" })).default("x")`)
	})

	It("Should name a field of several words in its length check", func() {
		source := `
			@ts output "out"

			Item struct {
				redirect_uri string @validate { max_length 2048 }
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(`zod.maxLength(2048, { label: "Redirect URI" })`)
	})

	It("Should leave out a minimum length of 1 on a required string", func() {
		source := `
			@ts output "out"

			Item struct {
				name string @validate {
					required
					min_length 1
				}
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(`name: z.string().min(1, "Name is required"),`)
	})

	It("Should leave out a minimum length of 0", func() {
		source := `
			@ts output "out"

			Item struct {
				name string @validate { min_length 0 }
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(`name: z.string(),`)
	})

	It("Should emit min(1, ...) for required string", func() {
		source := `
			@ts output "out"

			Item struct {
				name string @validate { required }
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(`.min(1, "Name is required")`)
	})

	It("Should skip the other string rules of an empty required string", func() {
		source := `
			@ts output "out"

			Item struct {
				host string @validate {
					required
					max_length 253
					pattern "^[a-z]+$" "must be lowercase letters"
				}
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			`host: z.string().min(1, "Host is required").check(zod.maxLength(253, { label: "Host", when: zod.filled })).refine((v) => /^[a-z]+$/u.test(v), { error: "must be lowercase letters", when: zod.filled })`,
		)
	})

	It("Should treat a minimum length of 1 as required", func() {
		source := `
			@ts output "out"

			Item struct {
				host string @validate {
					min_length 1
					pattern "^[a-z]+$" "must be lowercase letters"
				}
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			`host: z.string().min(1, "Host is required").refine((v) => /^[a-z]+$/u.test(v), { error: "must be lowercase letters", when: zod.filled })`,
		)
	})

	It("Should skip the min length and byte rules of an empty required string", func() {
		source := `
			@ts output "out"

			Item struct {
				code string @validate {
					required
					min_length 3
					max_bytes 64
				}
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			`code: z.string().min(1, "Code is required").check(zod.minLength(3, { label: "Code", when: zod.filled })).check(zod.maxUTF8Bytes(64, { label: "Code", when: zod.filled }))`,
		)
	})

	It("Should name the pattern of a required string that has no message", func() {
		source := `
			@ts output "out"

			Item struct {
				slug string @validate {
					required
					pattern "^[a-z]+$"
				}
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			`slug: z.string().min(1, "Slug is required").refine((v) => /^[a-z]+$/u.test(v), { error: "must match ^[a-z]+$", when: zod.filled })`,
		)
	})

	It("Should label a required field in sentence case", func() {
		source := `
			@ts output "out"

			Item struct {
				redirect_uri string @validate { required }
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(`.min(1, "Redirect URI is required")`)
	})

	It("Should require a required list to hold an element", func() {
		source := `
			@ts output "out"

			Item struct {
				names string[] @validate { required }
				tags string[]? @validate { required }
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		ExpectContent(resp, "types.gen.ts").
			ToContain(
				`names: z.string().array().min(1, "Names is required"),`,
				`tags: zod.nullToUndefined(z.string().array()),`,
			)
	})

	It("Should refine a struct with an lt rule", func() {
		source := `
			@ts output "out"

			Range struct {
				lower float64 { @ts validate lt upper }
				upper float64
			}

			Bounds struct<T extends numeric = float64> {
				lower T { @ts validate lt upper "lower must be below upper" }
				upper T
			}
		`
		resp := MustGenerate(source, "range", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			`.refine((v) => v.lower < v.upper, { path: ["lower"], `+
				`error: "must be less than upper" })`,
			`.refine((v) => v.lower < v.upper, { path: ["lower"], `+
				`error: "lower must be below upper" })`,
		)
	})

	It("Should refine a struct with a max_samples_per_read rule", func() {
		source := `
			@ts output "out"

			Chan struct {
				disabled bool = false
				enabled  bool = false
			}

			Cfg struct {
				sample_rate float64
				stream_rate float64
				channels    Chan[]

				@validate max_samples_per_read 100 sample_rate stream_rate channels unless disabled
			}

			On struct {
				sample_rate float64
				stream_rate float64
				channels    Chan[]

				@validate max_samples_per_read 100 sample_rate stream_rate channels if enabled
			}

			All struct {
				sample_rate float64
				stream_rate float64
				channels    Chan[]

				@validate max_samples_per_read 100 sample_rate stream_rate channels
			}
		`
		resp := MustGenerate(source, "cfg", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			`.refine((v) => v.streamRate <= 0 || Math.floor(v.sampleRate / v.streamRate) * `+
				`Math.max(v.channels.filter((c) => !c.disabled).length, 1) <= 100, `+
				`{ path: ["sampleRate"], error: "must be at most 100 times the stream `+
				`rate, divided by the number of channels that are not disabled, or by 1 `+
				`when there are none" })`,
			`Math.max(v.channels.filter((c) => c.enabled).length, 1) <= 100`,
			`Math.max(v.channels.length, 1) <= 100`,
		)
	})

	It("Should fit absent defaults to an lte rule and export its check", func() {
		source := `
			@ts output "out"

			Base struct {
				sample_rate float64 = 10
				stream_rate float64 = 5 { @validate lte sample_rate }
			}

			Child struct extends Base {
				sample_rate float64 = 50
				stream_rate float64 = 25
			}

			Other struct extends Base {
				name string
			}
		`
		resp := MustGenerate(source, "cfg", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			`streamRate: z.number().default(5),
}).check(zod.fitDefaults("streamRate", "sampleRate"));`,
			"const childZSchema = baseZ\n  .safeExtend({",
			"const otherZSchema = baseZ\n  .extend({",
			`export const validateBaseStreamRate = zod.atMost("streamRate", "sampleRate", `+
				`"Stream rate must be less than or equal to the sample rate");`,
		).
			ToNotContain(".omit(")
		content := string(resp.Files[0].Content)
		Expect(strings.Count(content, "zod.fitDefaults(")).To(Equal(1))
		Expect(strings.Count(content, "zod.atMost(")).To(Equal(1))
	})

	It("Should reshape a refined parent without omit or partial", func() {
		source := `
			@ts output "out"

			Base struct {
				name string
				low  float64 { @ts validate lt high }
				high float64
			}

			Dropped struct extends Base {
				-name
			}

			Loose struct extends Base {
				name string?
			}
		`
		resp := MustGenerate(source, "cfg", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			`const droppedZSchema = z.object({
  low: z.number(),
  high: z.number(),
}).refine(`,
			`const looseZSchema = baseZ
  .safeExtend({
    name: z.string().optional(),
  }).refine(`,
		).ToNotContain(".omit(", ".partial(")
	})

	It(
		"Should type the defaulted fields of a refined parent as input without partial",
		func() {
			source := `
			@ts output "out"

			Base struct<Config extends record = record> {
				name   string = "x"
				config Config
				low    float64 { @ts validate lt high }
				high   float64
			}

			New struct<Config extends record = record> extends Base<Config> {
				@ts {
					use_input
					concrete_types
				}
			}
		`
			resp := MustGenerate(source, "cfg", loader, p)
			ExpectContent(resp, "types.gen.ts").ToContain(
				"  baseZ(config).refine(",
				`= optional.Optional<Base<Config>, "name">;`,
			).ToNotContain(".partial(")
		},
	)

	It("Should let a union variant override a field of a refined base", func() {
		source := `
			@ts output "out"

			Base struct {
				sample_rate float64 = 10
				stream_rate float64 = 5 { @validate lte sample_rate }
			}

			Payload struct {
				name string
			}

			Choice union on type extends Base {
				fast {
					sample_rate float64 = 50
				}
				named Payload
			}

			Plain union on type {
				first {
					sample_rate float64 = 50
				}
			}
		`
		resp := MustGenerate(source, "cfg", loader, p)
		ExpectContent(resp, "types.gen.ts").ToContain(
			"const fastChoiceZSchema = baseZ.safeExtend({",
			"const namedChoiceZSchema = baseZ.safeExtend(payloadZ.shape).safeExtend({",
			"const firstPlainZSchema = z.object({",
		).ToNotContain("baseZ.extend(")
	})

	Describe("Restated fields", func() {
		const base = `
			@ts output "out"

			Base struct {
				rate float64 = 10 { @validate gt 0 }
			}
		`

		It("Should keep the parent rules when a child changes the default", func() {
			resp := MustGenerate(base+`
				Child struct extends Base {
					rate float64 = 50
				}
			`, "item", loader, p)
			ExpectContent(resp, "types.gen.ts").
				ToContain(`rate: z.number().gt(0).default(50),`)
		})

		It("Should restate a field whose only change is a rule", func() {
			resp := MustGenerate(base+`
				Child struct extends Base {
					rate float64 = 10 { @validate max 100 }
				}
			`, "item", loader, p)
			ExpectContent(resp, "types.gen.ts").ToContain(
				`.omit({ rate: true })`,
				`rate: z.number().gt(0).max(100).default(10),`,
			)
		})

		It("Should restate a field that becomes optional and adds a rule", func() {
			resp := MustGenerate(base+`
				Child struct extends Base {
					rate float64? { @validate max 100 }
				}
			`, "item", loader, p)
			ExpectContent(resp, "types.gen.ts").
				ToContain(`.omit({ rate: true })`, `rate: z.number().gt(0).max(100)`).
				ToNotContain(`.partial(`)
		})

		It(
			"Should keep the base rules when a union variant changes the default",
			func() {
				resp := MustGenerate(base+`
				Choice union on type extends Base {
					first {
						rate float64 = 7
					}
				}
			`, "item", loader, p)
				ExpectContent(resp, "types.gen.ts").
					ToContain(`rate: z.number().gt(0).default(7),`)
			},
		)
	})

	It("Should leave fields without validation untouched", func() {
		source := `
			@ts output "out"

			Item struct {
				name string
			}
		`
		resp := MustGenerate(source, "item", loader, p)
		content := MustContentOf(resp, "types.gen.ts")
		Expect(content).ToNot(ContainSubstring(".min("))
		Expect(content).ToNot(ContainSubstring(".max("))
		Expect(content).ToNot(ContainSubstring(".regex("))
		Expect(content).ToNot(ContainSubstring(".default("))
	})

	It(
		"Should apply a rule on a defaulted type parameter field to its fallback",
		func() {
			source := `
			@ts output "out"

			Range struct<T extends numeric = float64> {
				lower T {
					@validate min 0
				}
			}
		`
			resp := MustGenerate(source, "range", loader, p)
			ExpectContent(
				resp,
				"types.gen.ts",
			).ToContain(`lower: t ?? z.number().min(0),`)
		},
	)
})
