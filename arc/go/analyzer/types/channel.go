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

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
)

// CheckChannel reports whether code can read or write sym. When sym is a channel, or a
// variable that holds one, whose data type Arc has no type for, such as bytes, it adds
// an error at ctx that names the channel and reports false.
func CheckChannel[T antlr.ParserRuleContext](
	ctx context.Context[T],
	sym *symbol.Symbol,
) bool {
	if sym.Type.Kind != types.KindChan || sym.Type.Unwrap().Kind != types.KindInvalid {
		return true
	}
	name := sym.Name
	if sym.SourceID != nil {
		channel, err := ctx.Scope.ResolveChannelKey(ctx, uint32(*sym.SourceID))
		if err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
			return false
		}
		name = channel.Name
	}
	ctx.Diagnostics.Add(codes.UnsupportedChannel.Atf(ctx.AST,
		"Arc has no type for the data type of channel '%s'", name))
	return false
}

// CheckWritable reports whether a program can write the channel that sym is or holds,
// and adds an error when it can only read it. It accepts an input of a function and a
// variable that holds one, since only a call gives the channel.
func CheckWritable[T antlr.ParserRuleContext](
	ctx context.Context[T],
	sym *symbol.Symbol,
) bool {
	channel := sym
	if sym.SourceID != nil {
		var err error
		channel, err = ctx.Scope.ResolveChannelKey(ctx, uint32(*sym.SourceID))
		if _, undefined := errors.AsType[*symbol.UndefinedSymbolError](err); undefined {
			return true
		}
		if err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
			return false
		}
	}
	if channel.Kind != symbol.KindChannel {
		return true
	}
	if types.ChanDirectionWrite.CheckCompatibility(channel.Type.ChanDirection) == nil {
		return true
	}
	ctx.Diagnostics.Add(codes.ReadOnlyWrite.Atf(ctx.AST,
		"cannot write to channel '%s': it is read-only", channel.Name))
	return false
}

// KeyOnly reports whether fn uses the channel of its input name only by key. It does
// when the data type of the channel is a type variable that no other input or output of
// fn uses, so no value of the channel enters or leaves fn.
func KeyOnly(fn types.Type, name string) bool {
	param, ok := fn.Inputs.Get(name)
	elem := param.Type.Unwrap()
	if !ok || param.Type.Kind != types.KindChan || elem.Kind != types.KindVariable {
		return false
	}
	for _, p := range fn.Inputs {
		if p.Name != name && usesVariable(p.Type, elem.Name) {
			return false
		}
	}
	for _, p := range fn.Outputs {
		if usesVariable(p.Type, elem.Name) {
			return false
		}
	}
	return true
}

func usesVariable(t types.Type, name string) bool {
	uses := func(p types.Param) bool { return usesVariable(p.Type, name) }
	return (t.Kind == types.KindVariable && t.Name == name) ||
		(t.Elem != nil && usesVariable(*t.Elem, name)) ||
		(t.Constraint != nil && usesVariable(*t.Constraint, name)) ||
		slices.ContainsFunc(t.Inputs, uses) ||
		slices.ContainsFunc(t.Outputs, uses)
}
