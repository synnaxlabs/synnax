// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types_test

import (
	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/oracle/plugin/ts/types"
	. "github.com/synnaxlabs/oracle/testutil"
)

const aliasTelem = `
@ts output "x/ts/src/telem"

TimeStamp int64 {
	@ts hand
}

TimeSpan int64 {
	@ts hand
}

NumericTimeSpan = TimeSpan {
	@ts hand
}
`

const aliasBase = `
import "schemas/x/telem"

@ts output "client/ts/src/base"

Stamp = telem.TimeStamp

Span = telem.TimeSpan

Data = record

Labels = string[]

Index = map<string, int32>

Labeled struct {
	label  string
	hidden bool
}

Box struct<T> {
	item T
}

Valve struct extends Labeled {
	open bool
}

Credentials struct {
	username string
}

Size enum {
	small = "small"
	large = "large"
}

Sized struct {
	size Size
}

Edge union on variant {
	pipe Labeled
}
`

const aliasHead = `
import "schemas/base"

@ts output "client/ts/src/test"

Labeled = base.Labeled
Box<T> = base.Box<T>
Valve = base.Valve
Credentials = base.Credentials
Size = base.Size
Sized = base.Sized
Edge = base.Edge
Stamp = base.Stamp
Span = base.Span
Data = base.Data
Labels = base.Labels
Index = base.Index
Moment Stamp
Names string[]
Quad = float64[4]
`

const aliasStatus = `
@ts output "client/ts/src/status"

Status struct<Details?> {
	key     string = create { @key }
	details Details?
	@ts concrete_types
	@create
}
`

var _ = Describe("TS aliases", func() {
	var (
		loader      *MockFileLoader
		typesPlugin *types.Plugin
	)

	BeforeEach(func() {
		loader = NewMockFileLoader().
			Add("schemas/x/telem", aliasTelem).
			Add("schemas/base", aliasBase).
			Add("schemas/status", aliasStatus)
		typesPlugin = types.New(types.DefaultOptions())
	})

	generate := func(use string) *ContentExpectation {
		GinkgoHelper()
		resp := MustGenerate(aliasHead+use, "test", loader, typesPlugin)
		return ExpectContent(resp, "test/types.gen.ts")
	}

	It("Should extend the schema of an aliased parent", func() {
		generate(`
			Panel struct extends Labeled {
				width float64
			}
		`).ToContain(
			"const panelZSchema = labeledZ\n  .extend({\n    width: z.number(),",
		)
	})

	It("Should extend the schema of a generic aliased parent", func() {
		generate(`
			Crate struct<T> extends Box<T> {
				count int32
			}
		`).ToContain(
			"export const crateZ = <T extends z.ZodType>(t: T) =>\n" +
				"  base.boxZ(t)\n    .extend({",
		)
	})

	It("Should extend a variant from an aliased payload", func() {
		generate(`
			Node union on variant {
				valve Valve
			}
		`).ToContain("const valveNodeZSchema = valveZ.extend({")
	})

	It("Should extend a variant from an aliased union base", func() {
		generate(`
			Shape union on kind extends Labeled {
				circle Credentials
			}
		`).ToContain(
			"const circleShapeZSchema = labeledZ.extend(credentialsZ.shape).extend({",
		)
	})

	It(
		"Should omit a field a variant drops from an aliased base",
		func() {
			generate(`
			Node union on variant {
				tank extends Labeled {
					-hidden
					depth float64
				}
			}
		`).ToContain(
				"const tankNodeZSchema = labeledZ.omit({ hidden: true }).extend({",
			)
		},
	)

	It("Should keep an aliased optional union nullable", func() {
		generate(`
			Panel struct {
				edge Edge?
			}
		`).ToContain("edge: zod.nullToUndefined(edgeZ),")
	})

	It("Should type the fields of an aliased struct default", func() {
		generate(`
			Panel struct {
				sized Sized = { size = large }
			}
		`).ToContain(`sized: sizedZ.prefault({ size: "large" }),`)
	})

	It("Should constrain a type parameter by an aliased enum", func() {
		generate(`
			Tray struct<T extends Size> {
				item T
			}
		`).ToContain("T extends z.ZodType<Size>")
	})

	DescribeTable(
		"Should parse a field of an alias as a field of its target",
		func(field, expected string) {
			generate("Panel struct {\n" + field + "\n}\n").ToContain(expected)
		},
		Entry("a now default on an alias of a timestamp",
			"created Stamp = now", "created: stampZ.default(() => TimeStamp.now()),"),
		Entry("a now default on a distinct type over an alias of a timestamp",
			"created Moment = now", "created: momentZ.default(() => TimeStamp.now()),"),
		Entry("a zero default on an alias of a timespan",
			"span Span = 0", "span: spanZ.default(TimeSpan.ZERO),"),
		Entry("a numeric default on an alias of a timespan",
			"span Span = 5", "span: spanZ.default(new TimeSpan(5)),"),
		Entry(
			"a numeric default on an alias hand-written as a number",
			"span telem.NumericTimeSpan = 5",
			"span: telem.numericTimeSpanZ.default(5),",
		),
		Entry(
			"bounds on an alias hand-written as a number",
			"span telem.NumericTimeSpan = 5 {\n@validate min 1\n@validate max 9\n}",
			"span: telem.numericTimeSpanZ.check(z.gte(1), z.lte(9)).default(5),",
		),
		Entry(
			"bounds on a field typed as an alias hand-written as a number",
			"span telem.TimeSpan = 5 {\n@ts type telem.NumericTimeSpan\n"+
				"@validate min 1\n@validate max 9\n}",
			"span: telem.numericTimeSpanZ.check(z.gte(1), z.lte(9)).default(5),",
		),
		Entry(
			"a required timespan, which compares its value",
			"span telem.TimeSpan {\n@validate required\n}",
			`span: telem.timeSpanZ.refine((v) => Number(v.valueOf()) !== 0, "Span is required"),`,
		),
		Entry(
			"a required alias of a timespan, which compares its value",
			"span Span {\n@validate required\n}",
			`span: spanZ.refine((v) => Number(v.valueOf()) !== 0, "Span is required"),`,
		),
		Entry(
			"bounds on an alias of a timespan, which compare its value",
			"span Span {\n@validate min 1\n}",
			`span: spanZ.refine((v) => v.valueOf() >= 1, "must be at least 1"),`,
		),
		Entry(
			"a step on a timespan, which divides its nanoseconds",
			"span telem.TimeSpan {\n@validate multiple_of 1s\n}",
			`span: telem.timeSpanZ.refine((v) => (typeof v.valueOf() === "bigint" || Number.isInteger(v.valueOf())) && BigInt(v.valueOf()) % 1000000000n === 0n, "must be a multiple of 1000000000")`,
		),
		Entry(
			"a step on an alias hand-written as a number",
			"span telem.NumericTimeSpan {\n@validate multiple_of 5\n}",
			`span: telem.numericTimeSpanZ.refine((v) => (typeof v.valueOf() === "bigint" || Number.isInteger(v.valueOf())) && BigInt(v.valueOf()) % 5n === 0n, "must be a multiple of 5")`,
		),
		Entry("an alias of a record", "data Data", "data: dataZ.default(() => ({})),"),
		Entry("an optional alias of a record",
			"data Data?", "data: zod.nullToUndefined(dataZ),"),
		Entry("an alias of an array, whose declaration sets the default",
			"labels Labels", "labels: labelsZ,"),
		Entry("an alias of a fixed-size array", "corners Quad", "corners: quadZ,"),
		Entry("an optional alias of an array",
			"labels Labels?", "labels: zod.nullToUndefined(labelsZ),"),
		Entry("an alias of a map", "index Index", "index: indexZ.default(() => ({})),"),
		Entry("an optional alias of a map",
			"index Index?", "index: zod.nullToUndefined(indexZ),"),
		Entry(
			"a distinct collection, which is not an alias",
			"names Names",
			"names: namesZ,",
		),
		Entry("an alias of a record with a type override",
			"data Data {\n@ts type string\n}", "data: z.string(),"),
	)

	DescribeTable("Should name an enum constraint through the package that declares it",
		func(schema, typeParams string, expected ...string) {
			loader.Add("schemas/other", `
				import "schemas/base"

				@ts output "client/ts/src/other"

				Size = base.Size
			`)
			resp := MustGenerate(`
				import "schemas/`+schema+`"

				@ts output "client/ts/src/test"

				Tray struct<`+typeParams+`> {
					item T
					@ts concrete_types
				}
			`, "test", loader, typesPlugin)
			ExpectContent(resp, "test/types.gen.ts").ToContain(expected...)
		},
		Entry("an enum", "base", "T extends base.Size = base.Size",
			`import { base } from "@/base";`,
			"<T extends z.ZodType<base.Size> = typeof base.sizeZ>",
			"item: t ?? base.sizeZ,",
		),
		Entry(
			"an imported alias of an enum",
			"other",
			"T extends other.Size = other.Size",
			`import { other } from "@/other";`,
			"<T extends z.ZodType<other.Size> = typeof other.sizeZ>",
			"item: t ?? other.sizeZ,",
		),
		Entry("an optional parameter", "other", "T? extends other.Size",
			"item: [T] extends [z.ZodNever] ? typeof other.sizeZ : T;",
		),
	)

	DescribeTable("Should project a create field typed through an alias to its New",
		func(decls, expected string) {
			resp := MustGenerate(`
			import "schemas/status"

			@ts output "client/ts/src/device"

			DeviceStatusDetails struct {
				rack int64
			}
			`+decls+`
			Device struct<Properties extends record = record> {
				key        string = create { @key }
				properties Properties
				status     Health?
				@ts concrete_types
				@create
			}
			`, "device", loader, typesPlugin)
			ExpectContent(resp, "device/types.gen.ts").ToContain(expected)
		},
		Entry("an alias chain", `
			DeviceStatus = status.Status<DeviceStatusDetails>
			Health = DeviceStatus
		`, "status?: status.New<typeof deviceStatusDetailsZ>;"),
		Entry("an aliased details type", `
			Info = DeviceStatusDetails
			Health = status.Status<Info>
		`, "status?: status.New<typeof infoZ>;"),
	)
})
