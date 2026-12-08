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
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/resolution"
)

// The schemas that the x/ts/src/filter helpers build for the parts of the types that a
// filter derives. A derived type calls a helper only when its fields hold the schema
// that the helper builds, so the shape stays the same.
const (
	limitZod      = "z.uint32().optional()"
	seqZod        = "z.int().nonnegative().default(0)"
	descendingZod = "z.boolean().default(false)"
)

// Shared helper kinds, the names of the x/ts/src/filter functions that build them.
const (
	sharedWhere    = "whereZ"
	sharedOrder    = "orderZ"
	sharedRequest  = "requestZ"
	sharedResponse = "responseZ"
)

// applyShared sets sd to build its schema with a shared helper when entry is a type
// that a filter derives, and its fields hold the schema that the helper builds.
// SharedFields are the fields that sd passes to the helper.
func applyShared(sd *structData, entry resolution.Type, table *resolution.Table) {
	if sd.IsGeneric || sd.HasExtends || sd.Refines != "" || len(sd.Fields) == 0 {
		return
	}
	schema := casing.CamelAcronym(sd.TSName) + "Z"
	switch {
	case entry.Filter != nil:
		if len(sd.Fields) < 3 || !sd.IsRecursive || !sd.Strict {
			return
		}
		tree := sd.Fields[:3]
		self := "zod.nullToUndefined(" + schema + ".array())"
		if tree[0].TSName != "and" || tree[0].ZodType != self ||
			tree[1].TSName != "or" || tree[1].ZodType != self ||
			tree[2].TSName != "not" || tree[2].ZodType != schema+".optional()" {
			return
		}
		sd.Shared, sd.SharedFields = sharedWhere, sd.Fields[3:]
	case derivedOrder(entry, table):
		if len(sd.Fields) != 2 || sd.Fields[0].TSName != "field" ||
			sd.Fields[1].TSName != "descending" ||
			sd.Fields[1].ZodType != descendingZod {
			return
		}
		sd.Shared, sd.SharedArg = sharedOrder, sd.Fields[0].ZodType
	case sd.Request:
		where := sd.Fields[0]
		limit := slices.IndexFunc(sd.Fields, func(f fieldData) bool {
			return f.TSName == "limit"
		})
		if where.TSName != "where" || limit < 0 ||
			sd.Fields[limit].ZodType != limitZod {
			return
		}
		arg, ok := strings.CutSuffix(where.ZodType, ".optional()")
		if !ok {
			return
		}
		sd.Shared, sd.SharedArg = sharedRequest, arg
		sd.SharedFields = slices.Delete(slices.Clone(sd.Fields), limit, limit+1)[1:]
	case derivedResponse(entry, table):
		last := sd.Fields[len(sd.Fields)-1]
		if last.TSName != "seq" || last.ZodType != seqZod {
			return
		}
		sd.Shared, sd.SharedFields = sharedResponse, sd.Fields[:len(sd.Fields)-1]
	}
}

// derivedOrder reports whether entry is the Order that a filter of its namespace
// derives.
func derivedOrder(entry resolution.Type, table *resolution.Table) bool {
	return lo.SomeBy(table.StructTypes(), func(t resolution.Type) bool {
		return t.Filter != nil && t.Filter.Request != "" &&
			t.Namespace+".Order" == entry.QualifiedName
	})
}

// derivedResponse reports whether entry is the retrieve response that a filter
// derives.
func derivedResponse(entry resolution.Type, table *resolution.Table) bool {
	return lo.SomeBy(table.StructTypes(), func(t resolution.Type) bool {
		return t.Filter != nil && t.Filter.Response == entry.QualifiedName
	})
}
