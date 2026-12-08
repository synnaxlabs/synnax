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
	sharedRequest  = "retrieveRequestZ"
	sharedResponse = "retrieveResponseZ"
)

// applyShared sets sd to build its schema with a shared helper when entry is a type
// that a filter derives, and its fields hold the schema that the helper builds.
// SharedFields are the fields that sd passes to the helper. A Where calls its helper
// only when typed, since the helper reads the Where type that the file declares.
func applyShared(
	sd *structData, entry resolution.Type, table *resolution.Table, typed bool,
) {
	if sd.IsGeneric || sd.HasExtends || sd.Refines != "" || len(sd.Fields) == 0 {
		return
	}
	switch {
	case entry.Filter != nil:
		if typed && holdsTree(sd) {
			sd.Shared, sd.SharedFields = sharedWhere, sd.Fields[3:]
		}
	case derivedOrder(entry, table):
		if len(sd.Fields) == 2 && sd.Fields[0].TSName == "field" &&
			sd.Fields[1].TSName == "descending" &&
			sd.Fields[1].ZodType == descendingZod {
			sd.Shared, sd.SharedArg = sharedOrder, sd.Fields[0].ZodType
		}
	case sd.Request:
		limit := slices.IndexFunc(sd.Fields, func(f fieldData) bool {
			return f.TSName == "limit"
		})
		arg, optional := strings.CutSuffix(sd.Fields[0].ZodType, ".optional()")
		if sd.Fields[0].TSName == "where" && optional && limit >= 0 &&
			sd.Fields[limit].ZodType == limitZod {
			sd.Shared, sd.SharedArg = sharedRequest, arg
			sd.SharedFields = slices.Delete(slices.Clone(sd.Fields), limit, limit+1)[1:]
		}
	case derivedResponse(entry, table):
		last := sd.Fields[len(sd.Fields)-1]
		if last.TSName == "seq" && last.ZodType == seqZod {
			sd.Shared, sd.SharedFields = sharedResponse, sd.Fields[:len(sd.Fields)-1]
		}
	}
}

// holdsTree reports whether the first fields of sd are the and, or, and not of a
// recursive Where, as the shared helper builds them.
func holdsTree(sd *structData) bool {
	schema := casing.CamelAcronym(sd.TSName) + "Z"
	self := "zod.nullToUndefined(" + schema + ".array())"
	return len(sd.Fields) >= 3 && sd.IsRecursive &&
		sd.Fields[0].TSName == "and" && sd.Fields[0].ZodType == self &&
		sd.Fields[1].TSName == "or" && sd.Fields[1].ZodType == self &&
		sd.Fields[2].TSName == "not" && sd.Fields[2].ZodType == schema+".optional()"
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
