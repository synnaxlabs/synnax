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
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/parser"
	basetypes "github.com/synnaxlabs/arc/types"
)

// RateCast is a cast from a rate, or a series of rates, to a time span.
type RateCast struct {
	// AST is the cast.
	AST parser.ITypeCastContext
	// Source is the type of the operand. For a channel, it is the type of its values.
	Source basetypes.Type
	// Target is the type that the cast names.
	Target basetypes.Type
}

// RateCasts returns each cast from a rate to a time span that the analysis of ctx
// typed, in the order of the source.
func RateCasts[T antlr.ParserRuleContext](ctx context.Context[T]) []RateCast {
	var found []RateCast
	for node, typ := range ctx.TypeMap {
		cast, ok := node.GetParent().(parser.ITypeCastContext)
		if !ok || cast.Type_() == nil {
			continue
		}
		target, err := types.InferFromTypeContext(cast.Type_())
		// Analysis reports a type that does not infer.
		if err != nil {
			continue
		}
		source := ctx.Constraints.ResolveExpression(typ).UnwrapChan()
		if (source.Kind == basetypes.KindSeries) != (target.Kind == basetypes.KindSeries) ||
			!basetypes.UnitsReciprocal(source.Unwrap().Unit, target.Unwrap().Unit) {
			continue
		}
		found = append(found, RateCast{AST: cast, Source: source, Target: target})
	}
	slices.SortFunc(found, func(a, b RateCast) int {
		at, other := a.AST.GetStart(), b.AST.GetStart()
		return cmp.Or(
			cmp.Compare(at.GetLine(), other.GetLine()),
			cmp.Compare(at.GetColumn(), other.GetColumn()),
		)
	})
	return found
}
