// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/resolution"
)

var _ = Describe("applyShared", func() {
	const (
		where    = "thing.Where"
		order    = "thing.Order"
		request  = "thing.RetrieveRequest"
		response = "thing.RetrieveResponse"
		self     = "zod.nullToUndefined(whereZ.array())"
	)

	var table *resolution.Table

	field := func(name, zod string) fieldData {
		return fieldData{TSName: name, ZodType: zod}
	}

	entry := func(qualifiedName string) resolution.Type {
		return resolution.Type{
			Name:          strings.TrimPrefix(qualifiedName, "thing."),
			Namespace:     "thing",
			QualifiedName: qualifiedName,
			Form:          resolution.StructForm{},
		}
	}

	BeforeEach(func() {
		table = resolution.NewTable()
		filter := entry(where)
		filter.Filter = &resolution.Filter{Request: request, Response: response}
		Expect(table.Add(filter)).To(Succeed())
		for _, name := range []string{order, request, response} {
			Expect(table.Add(entry(name))).To(Succeed())
		}
	})

	DescribeTable(
		"Should keep the own schema of a type that the helper does not build",
		func(name string, sd structData) {
			typ := entry(name)
			if name == where {
				typ = table.MustGet(where)
			}
			sd.TSName = strings.TrimPrefix(name, "thing.")
			applyShared(&sd, typ, table)
			Expect(sd.Shared).To(BeEmpty())
			Expect(sd.SharedArg).To(BeEmpty())
			Expect(sd.SharedFields).To(BeEmpty())
		},
		Entry("a Where that is not recursive", where, structData{
			Strict: true,
			Fields: []fieldData{
				field("and", self),
				field("or", self),
				field("not", "whereZ.optional()"),
			},
		}),
		Entry("a Where whose and, or, and not differ", where, structData{
			Strict:      true,
			IsRecursive: true,
			Fields: []fieldData{
				field("and", "whereZ.array()"),
				field("or", self),
				field("not", "whereZ.optional()"),
			},
		}),
		Entry("an Order whose descending has no default", order, structData{
			Fields: []fieldData{
				field("field", "orderFieldZ"),
				field("descending", "z.boolean()"),
			},
		}),
		Entry("a request with no limit", request, structData{
			Request: true,
			Fields:  []fieldData{field("where", "whereZ.optional()")},
		}),
		Entry("a request whose where is required", request, structData{
			Request: true,
			Fields: []fieldData{
				field("where", "whereZ"),
				field("limit", limitZod),
			},
		}),
		Entry("a response with no seq", response, structData{
			Fields: []fieldData{field("things", "thingZ.array()")},
		}),
	)
})
