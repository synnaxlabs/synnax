// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package statement

import (
	"slices"

	"github.com/synnaxlabs/arc/compiler/context"
	"github.com/synnaxlabs/arc/compiler/expression"
	"github.com/synnaxlabs/arc/compiler/wasm"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	xmath "github.com/synnaxlabs/x/math"
)

func compoundOpToString(compoundOp parser.ICompoundOpContext) string {
	switch {
	case compoundOp.PLUS_ASSIGN() != nil:
		return "+"
	case compoundOp.MINUS_ASSIGN() != nil:
		return "-"
	case compoundOp.STAR_ASSIGN() != nil:
		return "*"
	case compoundOp.SLASH_ASSIGN() != nil:
		return "/"
	case compoundOp.PERCENT_ASSIGN() != nil:
		return "%"
	default:
		return ""
	}
}

func compileVariableDeclaration(
	ctx context.Context[parser.IVariableDeclarationContext],
) error {
	if localVar := ctx.AST.LocalVariable(); localVar != nil {
		return compileLocalVariable(ctx.Child(localVar))
	}
	if statefulVar := ctx.AST.StatefulVariable(); statefulVar != nil {
		return compileStatefulVariable(ctx.Child(statefulVar))
	}
	return errors.New("unknown variable declaration type")
}

func compileLocalVariable(ctx context.Context[parser.ILocalVariableContext]) error {
	name := ctx.AST.IDENTIFIER().GetText()
	varScope, err := ctx.Scope.Resolve(ctx, name)
	if err != nil {
		return err
	}
	// A reactive variable lowers at flow level; its declaration emits nothing.
	if varScope.IsReactive() {
		return nil
	}
	varType := varScope.Type

	// Special case: if LHS has channel type and RHS is a symbol with channel type,
	// just copy the channel key instead of reading from the channel.
	// This handles patterns like:
	//   sp := set_point  (where set_point is an input param with chan f32)
	//   sp2 := sp        (where sp is a variable with chan f32)
	//   alias := channel (where channel is a global KindChannel)
	if varType.Kind == types.KindChan || varScope.Kind == symbol.KindChannel {
		if rhsScope := resolveChannelSource(
			ctx,
			ctx.AST.Expression(),
		); rhsScope != nil {
			expression.EmitChannelKey(ctx, rhsScope)
			ctx.Writer.WriteLocalSet(varScope.ID)
			return nil
		}
	}

	exprCtx := ctx.Child(ctx.AST.Expression()).WithHint(varType)
	exprType, err := expression.Compile(exprCtx)
	if err != nil {
		return errors.Wrapf(
			err,
			"failed to compile initialization expression for '%s'",
			name,
		)
	}
	if !types.Equal(varType, exprType) {
		if err = expression.EmitCast(ctx, exprType, varType); err != nil {
			return err
		}
	}
	ctx.Writer.WriteLocalSet(varScope.ID)
	return nil
}

// channelSourceKind indicates the type of channel source found in an expression.
// resolveChannelSource returns the channel symbol expr names when expr is a lone name
// whose channel key a declaration can copy. It returns nil otherwise, and the
// declaration compiles expr as a value.
func resolveChannelSource(
	ctx context.Context[parser.ILocalVariableContext],
	expr parser.IExpressionContext,
) *symbol.Symbol {
	n := parser.ExpressionName(expr)
	if n.Head == "" {
		return nil
	}
	scope, err := ctx.Scope.ResolveName(ctx, n)
	if err != nil {
		return nil
	}
	if scope.Kind == symbol.KindChannel {
		return scope
	}
	if scope.Type.Kind != types.KindChan ||
		(scope.Kind != symbol.KindInput && scope.Kind != symbol.KindVariable) {
		return nil
	}
	// A variable from outside the function has a key only when it aliases a channel.
	if !expression.SameFunction(ctx.Scope, scope) && scope.SourceID == nil {
		return nil
	}
	return scope
}

// compileStatefulVariable handles stateful variable declarations (x $= expr).
func compileStatefulVariable(
	ctx context.Context[parser.IStatefulVariableContext],
) error {
	name := ctx.AST.IDENTIFIER().GetText()
	scope, err := ctx.Scope.Resolve(ctx, name)
	if err != nil {
		return err
	}
	varType := scope.Type

	// Emit state load-or-initialize operation
	// Push state key (variable ID)
	ctx.Writer.WriteI32Const(xmath.MustNarrow[int32](scope.ID))

	// Compile the initialization expression (analyzer guarantees type correctness)
	exprCtx := ctx.Child(ctx.AST.Expression()).WithHint(varType)
	exprType, err := expression.Compile(exprCtx)
	if err != nil {
		return errors.Wrapf(
			err,
			"failed to compile initialization for stateful variable '%s'",
			name,
		)
	}
	if types.WriteConverts(exprType.Unit, varType.Unit) {
		if err = expression.EmitCast(ctx, exprType, varType); err != nil {
			return err
		}
	}

	// Stack is now: [varID, initValue/initHandle]
	// Call appropriate state load function based on type
	if varType.Kind == types.KindSeries {
		ctx.Resolver.EmitStateLoadSeries(ctx.Writer, ctx.WriterID, *varType.Elem)
	} else {
		ctx.Resolver.EmitStateLoad(ctx.Writer, ctx.WriterID, varType)
	}

	// Stack is now: [value/handle]
	// Store in local variable
	ctx.Writer.WriteLocalSet(scope.ID)
	return nil
}

// compileIndexedAssignment handles indexed assignment statements (series[i] = value).
func compileIndexedAssignment(
	ctx context.Context[parser.IAssignmentContext],
	scope *symbol.Symbol,
	indexOrSlice parser.IIndexOrSliceContext,
) error {
	elemType := scope.Type.Unwrap()

	// Step 1: Push series handle onto stack
	emitSetElementTarget(ctx, scope)

	// Step 2: Compile and push index expression
	indexExpressions := indexOrSlice.AllExpression()
	if err := expression.CompileIndex(ctx, indexExpressions[0]); err != nil {
		return errors.Wrap(err, "failed to compile index expression")
	}

	// Step 3: Compile and push value expression
	exprType, err := expression.Compile(
		ctx.Child(ctx.AST.Expression()).WithHint(elemType),
	)
	if err != nil {
		return errors.Wrap(err, "failed to compile value expression")
	}
	if !types.Equal(elemType, exprType) {
		if err = expression.EmitCast(ctx, exprType, elemType); err != nil {
			return err
		}
	}

	// Stack is now: [series_handle, index, value]
	// Step 4: Call series_set_element_<type>(handle, index, value) -> handle
	emitSetElement(ctx, scope, elemType)
	return nil
}

// emitSetElementTarget pushes the series handle of an indexed write, after the state
// ID when the series is stateful.
func emitSetElementTarget(
	ctx context.Context[parser.IAssignmentContext],
	scope *symbol.Symbol,
) {
	if scope.Kind == symbol.KindStatefulVariable {
		ctx.Writer.WriteI32Const(xmath.MustNarrow[int32](scope.ID))
	}
	ctx.Writer.WriteLocalGet(scope.ID)
}

// emitSetElement sets the element of an indexed write and drops the handle it returns.
// A load of a stateful series can give a copy, so a stateful write also goes to the
// state.
func emitSetElement(
	ctx context.Context[parser.IAssignmentContext],
	scope *symbol.Symbol,
	elemType types.Type,
) {
	if scope.Kind == symbol.KindStatefulVariable {
		ctx.Resolver.EmitStateSetSeriesElement(ctx.Writer, ctx.WriterID, elemType)
	} else {
		ctx.Resolver.EmitSeriesSetElement(ctx.Writer, ctx.WriterID, elemType)
	}
	ctx.Writer.WriteOpcode(wasm.OpDrop)
}

// compileCompoundValue compiles the value that op joins to the target on the stack.
func compileCompoundValue(
	ctx context.Context[parser.IAssignmentContext],
	op string,
	target types.Type,
) (types.Type, error) {
	var (
		expr     = ctx.AST.Expression()
		elem     = target.Unwrap()
		exprType types.Type
		err      error
	)
	if op == "*" || op == "/" {
		exprType, _, err = expression.CompileOperand(
			ctx, target, expr, expression.Compile,
		)
		elem.Unit = exprType.Unwrap().Unit
	} else {
		exprType, err = expression.Compile(ctx.Child(expr).WithHint(elem))
	}
	if err != nil || exprType.Kind == types.KindSeries ||
		types.Equal(elem, exprType) {
		return exprType, err
	}
	return exprType, expression.EmitCast(ctx, exprType, elem)
}

// compileIndexedCompoundAssignment handles indexed compound assignment statements
// (series[i] += value).
//
//	Equivalent to: arr[i] = arr[i] op expr
func compileIndexedCompoundAssignment(
	ctx context.Context[parser.IAssignmentContext],
	scope *symbol.Symbol,
	indexOrSlice parser.IIndexOrSliceContext,
	compoundOp parser.ICompoundOpContext,
) error {
	elemType := scope.Type.Unwrap()
	indexExprs := indexOrSlice.AllExpression()
	op := compoundOpToString(compoundOp)

	// Step 1: Push handle and index for eventual set_element call
	emitSetElementTarget(ctx, scope)
	if err := expression.CompileIndex(ctx, indexExprs[0]); err != nil {
		return errors.Wrap(err, "failed to compile index expression")
	}
	// Stack: [handle, index]

	// Step 2: Read current value via series_index(handle, index)
	// We compile the index expression again (safe since index expressions are pure)
	ctx.Writer.WriteLocalGet(scope.ID)
	if err := expression.CompileIndex(ctx, indexExprs[0]); err != nil {
		return errors.Wrap(err, "failed to compile index expression")
	}
	ctx.Resolver.EmitSeriesIndex(ctx.Writer, ctx.WriterID, elemType)
	// Stack: [handle, index, current_value]

	// Step 3: Compile RHS expression
	_, err := compileCompoundValue(ctx, op, elemType)
	if err != nil {
		return errors.Wrap(err, "failed to compile value expression")
	}
	// Stack: [handle, index, current_value, expr_value]

	// Step 4: Apply binary operation
	if elemType.Kind == types.KindString && op == "+" {
		ctx.Resolver.EmitStringConcat(ctx.Writer, ctx.WriterID)
	} else {
		if err = ctx.Writer.WriteArithmetic(op, elemType); err != nil {
			return err
		}
	}
	// Stack: [handle, index, new_value]

	emitSetElement(ctx, scope, elemType)
	// Stack: []

	return nil
}

// compileSeriesCompoundAssignment handles whole-series compound assignment (series +=
// value).
//
// Equivalent to: series = series op expr (broadcast or element-wise).
func compileSeriesCompoundAssignment(
	ctx context.Context[parser.IAssignmentContext],
	scope *symbol.Symbol,
	compoundOp parser.ICompoundOpContext,
) error {
	sym := *scope
	varType := sym.Type
	elemType := *varType.Elem
	op := compoundOpToString(compoundOp)

	ctx.Writer.WriteLocalGet(scope.ID)

	exprType, err := compileCompoundValue(ctx, op, varType)
	if err != nil {
		return errors.Wrap(err, "failed to compile value expression")
	}
	isScalar := exprType.Kind != types.KindSeries
	if err = ctx.Resolver.EmitSeriesArithmetic(
		ctx.Writer,
		ctx.WriterID,
		op,
		elemType,
		isScalar,
	); err != nil {
		return err
	}

	switch sym.Kind {
	case symbol.KindVariable, symbol.KindInput:
		ctx.Writer.WriteLocalSet(scope.ID)
	case symbol.KindStatefulVariable:
		ctx.Writer.WriteLocalSet(scope.ID)
		ctx.Writer.WriteI32Const(xmath.MustNarrow[int32](scope.ID))
		ctx.Writer.WriteLocalGet(scope.ID)
		ctx.Resolver.EmitStateStoreSeries(ctx.Writer, ctx.WriterID, elemType)
	case symbol.KindChannel, symbol.KindFunction, symbol.KindBlock, symbol.KindOutput,
		symbol.KindSequence, symbol.KindStage, symbol.KindConstant, symbol.KindLoop,
		symbol.KindLoopVariable, symbol.KindModule, symbol.KindModuleAlias,
		symbol.KindAmbient:
		fallthrough
	default:
		return errors.Newf("compound assignment not supported for %v", sym.Kind)
	}

	return nil
}

func compileCompoundAssignment(
	ctx context.Context[parser.IAssignmentContext],
	scope *symbol.Symbol,
	compoundOp parser.ICompoundOpContext,
) error {
	// Handle indexed compound assignment (arr[i] += value)
	if indexOrSlice := ctx.AST.IndexOrSlice(); indexOrSlice != nil {
		return compileIndexedCompoundAssignment(ctx, scope, indexOrSlice, compoundOp)
	}

	sym := *scope
	varType := sym.Type

	// Handle whole-series compound assignment
	if varType.Kind == types.KindSeries {
		return compileSeriesCompoundAssignment(ctx, scope, compoundOp)
	}

	op := compoundOpToString(compoundOp)
	ctx.Writer.WriteLocalGet(scope.ID)

	_, err := compileCompoundValue(ctx, op, varType)
	if err != nil {
		return err
	}

	if varType.Kind == types.KindString && op == "+" {
		ctx.Resolver.EmitStringConcat(ctx.Writer, ctx.WriterID)
	} else {
		if err = ctx.Writer.WriteArithmetic(op, varType); err != nil {
			return err
		}
	}

	return emitCompoundStore(ctx, scope)
}

// emitCompoundStore stores the result of a compound assignment in its target.
func emitCompoundStore(
	ctx context.Context[parser.IAssignmentContext],
	scope *symbol.Symbol,
) error {
	varType := scope.Type
	switch scope.Kind {
	case symbol.KindVariable, symbol.KindInput:
		ctx.Writer.WriteLocalSet(scope.ID)
	case symbol.KindStatefulVariable:
		ctx.Writer.WriteLocalSet(scope.ID)
		ctx.Writer.WriteI32Const(xmath.MustNarrow[int32](scope.ID))
		ctx.Writer.WriteLocalGet(scope.ID)
		if varType.Kind == types.KindSeries {
			ctx.Resolver.EmitStateStoreSeries(
				ctx.Writer,
				ctx.WriterID,
				varType.Unwrap(),
			)
		} else {
			ctx.Resolver.EmitStateStore(ctx.Writer, ctx.WriterID, varType.Unwrap())
		}
	case symbol.KindOutput:
		return compileOutputAssignment(ctx, scope.Name, scope)
	case symbol.KindChannel, symbol.KindFunction, symbol.KindBlock,
		symbol.KindSequence, symbol.KindStage, symbol.KindConstant, symbol.KindLoop,
		symbol.KindLoopVariable, symbol.KindModule, symbol.KindModuleAlias,
		symbol.KindAmbient:
		fallthrough
	default:
		return errors.Newf("compound assignment not supported for %v", scope.Kind)
	}

	return nil
}

func compileAssignment(
	ctx context.Context[parser.IAssignmentContext],
) error {
	target := parser.AssignmentName(ctx.AST)
	name := target.String()
	scope, err := ctx.Scope.ResolveName(ctx, target)
	if err != nil {
		return err
	}
	if scope.IsReactive() {
		return nil
	}

	if compoundOp := ctx.AST.CompoundOp(); compoundOp != nil {
		return compileCompoundAssignment(ctx, scope, compoundOp)
	}

	if indexOrSlice := ctx.AST.IndexOrSlice(); indexOrSlice != nil {
		return compileIndexedAssignment(ctx, scope, indexOrSlice)
	}

	sym := *scope
	varType := sym.Type

	// A channel write pushes the key before the value, so the stack needs no temporary.
	if sym.Kind == symbol.KindChannel || (varType.Kind == types.KindChan &&
		(sym.Kind == symbol.KindVariable || sym.Kind == symbol.KindInput)) {
		expression.EmitChannelKey(ctx, scope)
	}

	targetType := varType.UnwrapChan()
	exprType, err := expression.Compile(
		ctx.Child(ctx.AST.Expression()).WithHint(targetType),
	)
	if err != nil {
		return errors.Wrapf(
			err,
			"failed to compile assignment expression for '%s'",
			name,
		)
	}
	if !types.Equal(targetType, exprType) {
		if err = expression.EmitCast(ctx, exprType, targetType); err != nil {
			return err
		}
	}

	return emitAssignmentStore(ctx, name, scope)
}

// emitAssignmentStore stores the value on top of the stack in the target of an
// assignment.
func emitAssignmentStore(
	ctx context.Context[parser.IAssignmentContext],
	name string,
	scope *symbol.Symbol,
) error {
	varType := scope.Type
	switch scope.Kind {
	case symbol.KindVariable:
		if varType.Kind == types.KindChan {
			ctx.Resolver.EmitChannelWrite(ctx.Writer, ctx.WriterID, varType.Unwrap())
		} else {
			ctx.Writer.WriteLocalSet(scope.ID)
		}
	case symbol.KindInput:
		if varType.Kind == types.KindChan {
			ctx.Resolver.EmitChannelWrite(ctx.Writer, ctx.WriterID, varType.Unwrap())
		} else {
			ctx.Writer.WriteLocalSet(scope.ID)
		}
	case symbol.KindStatefulVariable:
		// Stack: [value]
		// Need: [varID, value]
		ctx.Writer.WriteLocalSet(scope.ID)
		ctx.Writer.WriteI32Const(xmath.MustNarrow[int32](scope.ID))
		ctx.Writer.WriteLocalGet(scope.ID)
		if varType.Kind == types.KindSeries {
			ctx.Resolver.EmitStateStoreSeries(
				ctx.Writer,
				ctx.WriterID,
				varType.Unwrap(),
			)
		} else {
			ctx.Resolver.EmitStateStore(ctx.Writer, ctx.WriterID, varType.Unwrap())
		}
	case symbol.KindChannel:
		ctx.Resolver.EmitChannelWrite(ctx.Writer, ctx.WriterID, varType.Unwrap())
	case symbol.KindOutput:
		// Named output - needs special handling for multi-output routing
		if err := compileOutputAssignment(ctx, name, scope); err != nil {
			return err
		}
	case symbol.KindFunction, symbol.KindBlock, symbol.KindSequence, symbol.KindStage,
		symbol.KindConstant, symbol.KindLoop, symbol.KindLoopVariable,
		symbol.KindModule, symbol.KindModuleAlias, symbol.KindAmbient:
		fallthrough
	default:
		return errors.Newf("cannot assign to %v '%s'", scope.Kind, name)
	}

	return nil
}

// compileOutputAssignment handles assignment to named outputs in multi-output functions
// Memory layout at OutputMemoryBase:
//
//	[0:8]   dirty_flags (i64 bitmap)
//	[8:..] output values in declaration order
func compileOutputAssignment(
	ctx context.Context[parser.IAssignmentContext],
	outputName string,
	scope *symbol.Symbol,
) error {
	// Value is already on stack from expression compilation

	// Step 1: Store in local variable
	ctx.Writer.WriteLocalSet(scope.ID)

	// Step 2: Find the output index
	outputIndex := slices.IndexFunc(ctx.Outputs, func(p types.Param) bool {
		return p.Name == outputName
	})
	if outputIndex == -1 {
		return errors.Newf("output '%s' not found in outputs list", outputName)
	}

	// Step 3: Calculate memory offset for this output
	offset := outputOffset(ctx.Outputs, ctx.OutputMemoryBase, outputIndex)

	// Step 4: Write value to output memory
	// Store instruction needs: [address, value]
	ctx.Writer.WriteI32Const(xmath.Reinterpret[int32](offset))
	ctx.Writer.WriteLocalGet(scope.ID)
	// Stack: [address, value]

	// Write the appropriate store instruction based on type
	if err := emitOutputStore(ctx.Writer, scope.Type); err != nil {
		return err
	}

	// Step 5: Set the dirty flag bit
	// dirty_flags |= (1 << outputIndex)
	// Store instruction needs: [address, value]
	ctx.Writer.WriteI32Const(xmath.Reinterpret[int32](ctx.OutputMemoryBase))
	// Load current flags, compute new value, store
	ctx.Writer.WriteI32Const(xmath.Reinterpret[int32](ctx.OutputMemoryBase))
	ctx.Writer.WriteMemoryOp(wasm.OpI64Load, 3, 0)
	ctx.Writer.WriteI64Const(1)
	ctx.Writer.WriteI64Const(int64(outputIndex))
	ctx.Writer.WriteOpcode(wasm.OpI64Shl)
	ctx.Writer.WriteOpcode(wasm.OpI64Or)
	// Stack: [address, new_value]
	ctx.Writer.WriteMemoryOp(wasm.OpI64Store, 3, 0)
	return nil
}

// outputOffset returns the memory address of the output at index, past the 8-byte
// dirty flags at base.
func outputOffset(outputs types.Params, base uint32, index int) uint32 {
	offset := base + 8
	for i := range index {
		if outputs[i].Type.Kind == types.KindString {
			offset += 4
		} else {
			offset += xmath.MustNarrow[uint32](outputs[i].Type.Density())
		}
	}
	return offset
}

// emitOutputStore writes the store instruction for an output of type t.
func emitOutputStore(w *wasm.Writer, t types.Type) error {
	switch t.Kind {
	case types.KindI8, types.KindU8, types.KindBool:
		w.WriteMemoryOp(wasm.OpI32Store8, 0, 0)
	case types.KindI16, types.KindU16:
		w.WriteMemoryOp(wasm.OpI32Store16, 1, 0)
	case types.KindI32, types.KindU32:
		w.WriteMemoryOp(wasm.OpI32Store, 2, 0)
	case types.KindI64, types.KindU64:
		w.WriteMemoryOp(wasm.OpI64Store, 3, 0)
	case types.KindF32:
		w.WriteMemoryOp(wasm.OpF32Store, 2, 0)
	case types.KindF64:
		w.WriteMemoryOp(wasm.OpF64Store, 3, 0)
	case types.KindString:
		w.WriteMemoryOp(wasm.OpI32Store, 2, 0)
	case types.KindInvalid, types.KindChan, types.KindSeries, types.KindVariable,
		types.KindNumericConstant, types.KindIntegerConstant, types.KindFloatConstant,
		types.KindExactIntegerFloatConstant, types.KindFunction, types.KindSequence,
		types.KindStage, types.KindVarRef:
		fallthrough
	default:
		return errors.Newf("unsupported output type %v", t)
	}
	return nil
}
