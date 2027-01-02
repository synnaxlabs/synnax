// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package expression

import (
	"cmp"
	"slices"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
)

// CheckSeriesNegations adds a diagnostic for each '-' on a series of an unsigned type.
// It reads types from ctx.TypeMap, so run it after type unification, which can give a
// series literal its element type.
func CheckSeriesNegations[T antlr.ParserRuleContext](ctx context.Context[T]) {
	var found []diagnostics.Diagnostic
	for operand, typ := range ctx.TypeMap {
		negation, ok := operand.GetParent().(parser.IUnaryExpressionContext)
		if !ok || negation.MINUS() == nil {
			continue
		}
		value := typ.UnwrapChan()
		if value.Kind != types.KindSeries || !value.Unwrap().IsUnsignedInteger() {
			continue
		}
		// The inner '-' of '--x' has the error.
		if inner, ok := operand.(parser.IUnaryExpressionContext); ok &&
			inner.MINUS() != nil {
			continue
		}
		found = append(found, codes.InvalidOperand.Atf(
			negation, "operator - not supported for type %s", typ,
		).WithNote(
			"a series has no cast: negate each element as a signed type, such as -"+
				widerSigned(value.Unwrap()).String()+"(x[i])",
		))
	}
	slices.SortFunc(found, func(a, b diagnostics.Diagnostic) int {
		return cmp.Or(
			cmp.Compare(a.Range.Start.Line, b.Range.Start.Line),
			cmp.Compare(a.Range.Start.Character, b.Range.Start.Character),
			cmp.Compare(a.Message, b.Message),
		)
	})
	for _, d := range found {
		ctx.Diagnostics.Add(d)
	}
}

// widerSigned returns the smallest signed type that holds each value of the unsigned
// type t, or i64 for a u64.
func widerSigned(t types.Type) types.Type {
	switch t.Density() {
	case 1:
		return types.I16()
	case 2:
		return types.I32()
	default:
		return types.I64()
	}
}
