// Copyright 2027 Synnax Labs, Inc.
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

// Cast is a cast that the analysis typed.
type Cast struct {
	// AST is the cast.
	AST parser.ITypeCastContext
	// Source is the type of the operand. For a channel, it is the type of its values.
	Source basetypes.Type
	// Target is the type that the cast names.
	Target basetypes.Type
}

// Casts returns each cast that the analysis of ctx typed, in the order of the source.
// It also returns the ones that the analysis refused.
func Casts[T antlr.ParserRuleContext](ctx context.Context[T]) []Cast {
	var found []Cast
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
		source := ctx.Constraints.ApplySubstitutions(typ).UnwrapChan()
		found = append(found, Cast{AST: cast, Source: source, Target: target})
	}
	slices.SortFunc(found, func(a, b Cast) int {
		at, other := a.AST.GetStart(), b.AST.GetStart()
		return cmp.Or(
			cmp.Compare(at.GetLine(), other.GetLine()),
			cmp.Compare(at.GetColumn(), other.GetColumn()),
		)
	})
	return found
}

// Types returns the type of each node that the analysis of ctx typed. It first solves
// the types of the literals, since the analysis of a calculation does not.
func Types[T antlr.ParserRuleContext](
	ctx context.Context[T],
) map[antlr.ParserRuleContext]basetypes.Type {
	// A text that does not unify does not compile, so the types that it has are enough.
	_ = ctx.Constraints.Unify()
	resolved := make(map[antlr.ParserRuleContext]basetypes.Type, len(ctx.TypeMap))
	for node, typ := range ctx.TypeMap {
		resolved[node] = ctx.Constraints.ApplySubstitutions(typ)
	}
	return resolved
}
