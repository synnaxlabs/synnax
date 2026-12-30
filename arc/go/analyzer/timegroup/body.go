// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package timegroup

import (
	"context"
	"slices"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/set"
)

// body holds what a function body writes.
type body struct {
	ctx      context.Context
	fn       ir.Function
	typeMap  map[antlr.ParserRuleContext]types.Type
	scopes   map[antlr.ParserRuleContext]*symbol.Symbol
	segments [][]uint32
	// counts holds the number of writes of each channel that a segment holds.
	counts map[uint32]int
	// dirty holds the channels that the body writes outside of a segment.
	dirty set.Set[uint32]
	ok    bool
}

// walkBody returns the segments of the body of fn: runs of assignments in one
// statement list that write each of their channels once and cannot stop between their
// first and last write. It returns false when the body writes a channel through a
// parameter, an alias, or a call.
func walkBody(
	ctx context.Context,
	typeMap map[antlr.ParserRuleContext]types.Type,
	fn ir.Function,
) (*body, bool) {
	block, ok := fn.Body.AST.(parser.IBlockContext)
	if !ok || fn.Symbol == nil {
		return nil, false
	}
	b := &body{
		ctx:     ctx,
		fn:      fn,
		typeMap: typeMap,
		scopes:  make(map[antlr.ParserRuleContext]*symbol.Symbol),
		counts:  make(map[uint32]int),
		dirty:   make(set.Set[uint32]),
		ok:      true,
	}
	b.collectScopes(fn.Symbol)
	b.walkBlock(block)
	return b, b.ok
}

func (b *body) collectScopes(s *symbol.Symbol) {
	for _, c := range s.Children() {
		if c.Kind == symbol.KindBlock && c.AST != nil {
			b.scopes[c.AST] = c
		}
		if c.Kind == symbol.KindBlock || c.Kind == symbol.KindLoop {
			b.collectScopes(c)
		}
	}
}

func (b *body) walkBlock(block parser.IBlockContext) {
	scope, ok := b.scopes[block]
	if !ok {
		b.ok = false
		return
	}
	var segment []uint32
	end := func() {
		if len(segment) > 0 {
			b.segments = append(b.segments, segment)
			segment = nil
		}
	}
	for _, stmt := range block.AllStatement() {
		if key, value, clean := b.write(scope, stmt); clean {
			if len(segment) > 0 && (slices.Contains(segment, key) ||
				!b.safe(scope, value)) {
				end()
			}
			segment = append(segment, key)
			b.counts[key]++
			b.visit(scope, value)
			continue
		}
		end()
		b.visit(scope, stmt)
	}
	end()
}

// write returns the channel that stmt writes by its own name and the value, which has
// the type of the channel. It records any other write to a channel.
func (b *body) write(
	scope *symbol.Symbol,
	stmt parser.IStatementContext,
) (uint32, parser.IExpressionContext, bool) {
	var (
		name  parser.Name
		plain = true
	)
	expr, id, ok := parser.ChannelWrite(stmt)
	if ok {
		name = parser.IdentifierName(id)
	} else if assign := stmt.Assignment(); assign != nil {
		name, expr = parser.AssignmentName(assign), assign.Expression()
		plain = assign.CompoundOp() == nil && assign.IndexOrSlice() == nil
	} else {
		return 0, nil, false
	}
	target, err := scope.ResolveName(b.ctx, name, symbol.WithoutUsageTracking)
	if err != nil {
		b.ok = false
		return 0, nil, false
	}
	if target.Type.Kind != types.KindChan {
		return 0, nil, false
	}
	if target.Kind != symbol.KindChannel || target.SourceID != nil {
		b.ok = false
		return 0, nil, false
	}
	key := uint32(target.ID)
	stored, value := target.Type.Unwrap(), b.typeMap[expr]
	// A number with no unit is written as it is, in the unit of the channel.
	if value.Unwrap().Unit == nil {
		value = types.WithUnit(value, stored.Unwrap().Unit)
	}
	if !plain || !types.Equal(value, stored) {
		b.dirty.Add(key)
		return 0, nil, false
	}
	return key, expr, true
}

// visit walks the blocks of tree, and fails the body on a call to a function that
// writes a channel.
func (b *body) visit(scope *symbol.Symbol, tree antlr.Tree) {
	switch t := tree.(type) {
	case parser.IBlockContext:
		b.walkBlock(t)
		return
	case parser.IPostfixExpressionContext:
		if len(t.AllFunctionCallSuffix()) > 0 {
			callee, err := scope.ResolveName(
				b.ctx,
				parser.PrimaryName(t.PrimaryExpression()),
				symbol.WithoutUsageTracking,
			)
			if err != nil || len(callee.Channels.Write) > 0 {
				b.ok = false
			}
		}
	}
	for i := range tree.GetChildCount() {
		b.visit(scope, tree.GetChild(i))
	}
}

// safe reports whether node cannot stop the body or write a channel: number literals,
// variables and inputs of the function whose type is a number, and +, -, *,
// comparisons, and casts to a number of these.
func (b *body) safe(scope *symbol.Symbol, node antlr.Tree) bool {
	switch t := node.(type) {
	case parser.IExpressionContext:
		return b.safe(scope, t.LogicalOrExpression())
	case parser.ILogicalOrExpressionContext:
		operands := t.AllLogicalAndExpression()
		return len(operands) == 1 && b.safe(scope, operands[0])
	case parser.ILogicalAndExpressionContext:
		operands := t.AllEqualityExpression()
		return len(operands) == 1 && b.safe(scope, operands[0])
	case parser.IEqualityExpressionContext:
		return allSafe(b, scope, t.AllRelationalExpression())
	case parser.IRelationalExpressionContext:
		return allSafe(b, scope, t.AllAdditiveExpression())
	case parser.IAdditiveExpressionContext:
		return allSafe(b, scope, t.AllMultiplicativeExpression())
	case parser.IMultiplicativeExpressionContext:
		return len(t.AllSLASH()) == 0 && len(t.AllPERCENT()) == 0 &&
			allSafe(b, scope, t.AllUnaryExpression())
	case parser.IUnaryExpressionContext:
		if t.MINUS() != nil {
			return b.safe(scope, t.UnaryExpression())
		}
		return t.NOT() == nil && b.safe(scope, t.PowerExpression())
	case parser.IPowerExpressionContext:
		return t.CARET() == nil && b.safe(scope, t.PostfixExpression())
	case parser.IPostfixExpressionContext:
		return len(t.AllIndexOrSlice()) == 0 && len(t.AllFunctionCallSuffix()) == 0 &&
			b.safe(scope, t.PrimaryExpression())
	case parser.IPrimaryExpressionContext:
		switch {
		case t.Literal() != nil:
			return t.Literal().NumericLiteral() != nil
		case t.IDENTIFIER() != nil:
			return b.numberVariable(scope, t.IDENTIFIER().GetText())
		case t.Expression() != nil:
			return b.safe(scope, t.Expression())
		case t.TypeCast() != nil:
			cast := t.TypeCast()
			typ := cast.Type_()
			return typ.PrimitiveType() != nil && typ.UnitSuffix() == nil &&
				typ.PrimitiveType().NumericType() != nil &&
				b.safe(scope, cast.Expression())
		}
	}
	return false
}

func allSafe[T antlr.Tree](b *body, scope *symbol.Symbol, operands []T) bool {
	for _, o := range operands {
		if !b.safe(scope, o) {
			return false
		}
	}
	return true
}

// numberVariable reports whether name is a variable or an input of the function whose
// own type is a number.
func (b *body) numberVariable(scope *symbol.Symbol, name string) bool {
	sym, err := scope.Resolve(b.ctx, name, symbol.WithoutUsageTracking)
	if err != nil {
		return false
	}
	if sym.Kind != symbol.KindVariable && sym.Kind != symbol.KindStatefulVariable &&
		sym.Kind != symbol.KindInput {
		return false
	}
	if sym.Type.Kind == types.KindChan || sym.Type.Kind == types.KindSeries ||
		!sym.Type.IsNumeric() {
		return false
	}
	for s := sym.Parent; s != nil; s = s.Parent {
		if s == b.fn.Symbol {
			return true
		}
	}
	return false
}
