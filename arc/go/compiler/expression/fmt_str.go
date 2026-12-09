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
	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	xmath "github.com/synnaxlabs/x/math"
)

// emitFmtSegments lowers the segments the analyzer stored for strTerm into WASM on
// ctx.Writer: literals emit string.from_literal, and placeholders compile the
// expressions the analyzer parsed and typed. Assumes the analyzer has already run
// literal.FmtStrValidateSpec on every placeholder spec; the compiler emits spec bytes
// verbatim without revalidation.
func emitFmtSegments[T antlr.ParserRuleContext](
	ctx context.Context[T],
	strTerm antlr.TerminalNode,
) (types.Type, error) {
	segments, ok := ctx.FmtStrings[strTerm]
	if !ok {
		return types.Type{}, errors.Newf(
			"format string %s was not analyzed",
			strTerm.GetText(),
		)
	}
	if len(segments) == 0 {
		emitLiteralSegment(ctx, "")
		return types.String(), nil
	}
	for i, seg := range segments {
		if err := emitFmtSegment(ctx, seg); err != nil {
			return types.Type{}, err
		}
		if i > 0 {
			ctx.Resolver.EmitStringConcat(ctx.Writer, ctx.WriterID)
		}
	}
	return types.String(), nil
}

func emitFmtSegment[T antlr.ParserRuleContext](
	ctx context.Context[T],
	seg parser.FmtSegment,
) error {
	if seg.Expr == nil {
		emitLiteralSegment(ctx, seg.Text)
		return nil
	}
	t, err := Compile(ctx.Child(seg.Expr).WithHint(types.Type{}))
	if err != nil {
		return err
	}
	if t.Kind == types.KindString {
		if seg.Spec != "" {
			emitSpecBytes(ctx, seg.Spec)
			return ctx.Resolver.EmitStringFormat(
				ctx.Context,
				ctx.Writer,
				ctx.WriterID,
				ctx.Scope,
			)
		}
		return nil
	}
	if t.Kind == types.KindBool {
		return ctx.Resolver.EmitFixedImportCall(
			ctx.Context,
			ctx.Writer,
			ctx.WriterID,
			ctx.Scope,
			"strings",
			"from_bool",
		)
	}
	if t.IsNumeric() {
		if seg.Spec != "" {
			emitSpecBytes(ctx, seg.Spec)
			return ctx.Resolver.EmitNumericFormat(
				ctx.Context,
				ctx.Writer,
				ctx.WriterID,
				ctx.Scope,
				t,
			)
		}
		return ctx.Resolver.EmitNumericToString(
			ctx.Context,
			ctx.Writer,
			ctx.WriterID,
			ctx.Scope,
			t,
		)
	}
	return errors.Newf(
		"placeholder %q has type %s; only numeric, string, and bool types are supported",
		seg.Text,
		t,
	)
}

func emitSpecBytes[T antlr.ParserRuleContext](ctx context.Context[T], spec string) {
	specBytes := []byte(spec)
	offset := ctx.Module.AddData(specBytes)
	ctx.Writer.WriteI32Const(xmath.Reinterpret[int32](offset))
	ctx.Writer.WriteI32Const(xmath.MustNarrow[int32](len(specBytes)))
}

func emitLiteralSegment[T antlr.ParserRuleContext](
	ctx context.Context[T],
	text string,
) {
	bytes := []byte(text)
	offset := ctx.Module.AddData(bytes)
	ctx.Writer.WriteI32Const(xmath.Reinterpret[int32](offset))
	ctx.Writer.WriteI32Const(xmath.MustNarrow[int32](len(bytes)))
	ctx.Resolver.EmitStringFromLiteral(ctx.Writer, ctx.WriterID)
}
