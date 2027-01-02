// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package function implements semantic analysis for Arc function declarations.
//
// A function has a list of inputs and a list of outputs. One input may be the
// trigger: the param an upstream wire feeds in flow context. The analyzer collects
// the declared params into Inputs and records the trigger.
//
// The analyzer validates:
//   - Function names are unique
//   - Parameter names are unique
//   - Input and output types are valid
//   - Optional parameters come after required parameters
//   - Functions with return types return on all code paths
//   - Named outputs are assigned in the function body
package function

import (
	"slices"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/analyzer/codes"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/analyzer/statement"
	"github.com/synnaxlabs/arc/analyzer/structs"
	atypes "github.com/synnaxlabs/arc/analyzer/types"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/literal"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
)

// CollectDeclarations registers all function declarations in the symbol table,
// including their full signatures (inputs and outputs). This is called during
// the first pass of AnalyzeProgram to establish scopes and signatures before
// analyzing function bodies that may reference other functions.
func CollectDeclarations(ctx acontext.Context[parser.IProgramContext]) {
	for _, item := range ctx.AST.AllTopLevelItem() {
		if fn := item.FunctionDeclaration(); fn != nil {
			name := fn.IDENTIFIER().GetText()

			// Inputs come first, then triggers. The first trigger is the Trigger.
			var inputs, outputs types.Params
			rejectBodyInputs(ctx, fn.InputList())
			CollectInputs(ctx, fn.InputList(), &inputs)
			triggerStart := len(inputs)
			collectTriggers(ctx.Child(fn.TriggerList()), &inputs)
			collectOutputs(ctx, fn.OutputType(), &outputs)

			trigger := symbol.TriggerOnly
			if len(inputs) > triggerStart {
				trigger = symbol.TriggerInput(inputs[triggerStart].Name)
			}

			if _, err := ctx.Scope.Add(ctx, symbol.Symbol{
				Name: name,
				Kind: symbol.KindFunction,
				Exec: symbol.ExecBoth,
				Type: types.Function(types.FunctionProperties{
					Inputs:  inputs,
					Outputs: outputs,
				}),
				Trigger: trigger,
				AST:     fn,
			}); err != nil {
				ctx.Diagnostics.Add(diagnostics.Error(err, fn))
			}
		}
	}
	narrowStructParams(ctx)
}

// CollectInputs extracts input parameter types without adding them to scope.
func CollectInputs[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	inputList parser.IInputListContext,
	inputs *types.Params,
) {
	if inputList == nil {
		return
	}
	seenOptional := false
	for _, cfg := range inputList.AllInput() {
		inputName := cfg.IDENTIFIER().GetText()
		inputType := inferInputType(ctx, cfg)

		var defaultValue any
		if lit := cfg.Literal(); lit != nil && cfg.StructType() != nil {
			ctx.Diagnostics.Add(codes.StructValue.Atf(
				lit, "struct parameter '%s' cannot have a default", inputName,
			))
		} else if lit != nil && cfg.BodyType() == nil {
			value, err := parseDefault(lit, inputType)
			if err != nil {
				ctx.Diagnostics.Add(
					invalidDefault(err, "input parameter", inputName, lit),
				)
				// The zero value keeps the parameter optional, so a call has no error.
				value.Value = types.Zero(inputType)
			}
			defaultValue = value.Value
			seenOptional = true
		} else if seenOptional {
			ctx.Diagnostics.Add(codes.ParamOrder.Atf(
				cfg,
				"required input parameter %s cannot follow optional input parameters",
				inputName,
			))
		}

		*inputs = append(*inputs, types.Param{
			Name:  inputName,
			Type:  inputType,
			Value: defaultValue,
		})
	}
}

// rejectBodyInputs reports each input of a function that takes a stage or a sequence.
func rejectBodyInputs[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	inputList parser.IInputListContext,
) {
	if inputList == nil {
		return
	}
	for _, cfg := range inputList.AllInput() {
		if body := cfg.BodyType(); body != nil {
			ctx.Diagnostics.Add(codes.BodyDeclaration.Atf(
				body,
				"only a stage or sequence can have a stage or sequence parameter",
			))
		}
	}
}

// inferInputType infers the type of the input cfg and reports a type it cannot infer.
func inferInputType[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	cfg parser.IInputContext,
) types.Type {
	if body := cfg.BodyType(); body != nil {
		if body.STAGE() != nil {
			return types.Stage()
		}
		return types.Sequence()
	}
	if typeCtx := cfg.Type_(); typeCtx != nil {
		return inferType(ctx, typeCtx)
	}
	if structType := cfg.StructType(); structType != nil {
		t, _ := structs.ParamType(ctx, structType)
		return t
	}
	return types.Type{}
}

// inferType infers the type that typeCtx names and reports a type it cannot infer.
func inferType[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	typeCtx parser.ITypeContext,
) types.Type {
	t, err := atypes.InferFromTypeContext(typeCtx)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, typeCtx))
	}
	return t
}

// collectTriggers extracts trigger parameter types without adding them to scope.
func collectTriggers(
	ctx acontext.Context[parser.ITriggerListContext],
	inputs *types.Params,
) {
	if ctx.AST == nil {
		return
	}
	seenOptional := false
	for _, trigger := range ctx.AST.AllTrigger() {
		var triggerType types.Type
		if typeCtx := trigger.Type_(); typeCtx != nil {
			triggerType = inferType(ctx, typeCtx)
		}
		triggerName := trigger.IDENTIFIER().GetText()

		var defaultValue any
		if lit := trigger.Literal(); lit != nil {
			value, err := parseDefault(lit, triggerType)
			if err != nil {
				ctx.Diagnostics.Add(invalidDefault(err, "parameter", triggerName, lit))
				// The zero value keeps the parameter optional, so a call has no error.
				value.Value = types.Zero(triggerType)
			}
			defaultValue = value.Value
			seenOptional = true
		} else if seenOptional {
			ctx.Diagnostics.Add(codes.ParamOrder.Atf(
				trigger,
				"required parameter %s cannot follow optional parameters",
				triggerName,
			))
		}

		*inputs = append(*inputs, types.Param{
			Name:  triggerName,
			Type:  triggerType,
			Value: defaultValue,
		})
	}
}

// collectOutputs extracts output types without adding them to scope.
func collectOutputs[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	outputType parser.IOutputTypeContext,
	outputs *types.Params,
) {
	if outputType == nil {
		return
	}

	// Case 1: Single named output without parens (e.g., "result f64")
	if identifier := outputType.IDENTIFIER(); identifier != nil &&
		outputType.Type_() != nil {
		outputName := identifier.GetText()
		outputTypeVal := inferType(ctx, outputType.Type_())
		*outputs = append(*outputs, types.Param{Name: outputName, Type: outputTypeVal})
		return
	}

	// Case 2: Unnamed single output (e.g., "f64")
	if typeCtx := outputType.Type_(); typeCtx != nil {
		outputTypeVal := inferType(ctx, typeCtx)
		*outputs = append(
			*outputs,
			types.Param{Name: ir.DefaultOutputParam, Type: outputTypeVal},
		)
		return
	}

	// A struct is no return type, and a name that is no struct has its own error.
	if structType := outputType.StructType(); structType != nil {
		if _, decl := structs.ParamType(ctx, structType); decl != nil {
			ctx.Diagnostics.Add(codes.StructValue.Atf(
				structType, "a function cannot return the struct '%s'",
				structType.GetText(),
			).WithNote("a function returns a value, such as `f32`"))
		}
		return
	}

	// Case 3: Multiple or parenthesized outputs (e.g., "(result f64)" or "(a f64, b
	// f64)")
	if multiOutputBlock := outputType.MultiOutputBlock(); multiOutputBlock != nil {
		for _, namedOutput := range multiOutputBlock.AllNamedOutput() {
			outputName := namedOutput.IDENTIFIER().GetText()
			var outputTypeVal types.Type
			if typeCtx := namedOutput.Type_(); typeCtx != nil {
				outputTypeVal = inferType(ctx, typeCtx)
			}
			*outputs = append(
				*outputs,
				types.Param{Name: outputName, Type: outputTypeVal},
			)
		}
	}
}

// Analyze performs semantic analysis on a function declaration. This is called during
// the second pass after all declarations have been collected. The function signature
// (inputs and outputs) is already populated by CollectDeclarations; this function adds
// the parameters to the function's scope and analyzes the body.
func Analyze(ctx acontext.Context[parser.IFunctionDeclarationContext]) {
	name := ctx.AST.IDENTIFIER().GetText()
	fn, err := ctx.Scope.Resolve(ctx, name)
	if err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, ctx.AST))
		return
	}

	// Add inputs and outputs to the function's scope
	// (types are already populated by CollectDeclarations)
	AddInputsToScope(ctx, ctx.AST.InputList(), fn)
	addTriggersToScope(ctx.Child(ctx.AST.TriggerList()).WithScope(fn))
	addOutputsToScope(ctx, ctx.AST.OutputType(), fn)

	if block := ctx.AST.Block(); block != nil {
		statement.AnalyzeBlock(ctx.Child(block).WithScope(fn))
		outputs := fn.Type.Outputs
		returns := len(outputs) == 1 && outputs[0].Name == ir.DefaultOutputParam
		if returns && !blockAlwaysReturns(block) {
			ctx.Diagnostics.Add(codes.ReturnValue.Atf(ctx.AST,
				"function '%s' must return a value of type %s on all paths",
				name,
				outputs[0].Type,
			))
		}
		if !returns {
			for _, output := range outputs {
				if !checkOutputAssignedInBlock(block, output.Name) {
					ctx.Diagnostics.Add(codes.OutputNeverAssigned.Atf(ctx.AST,
						"output '%s' is never assigned in function '%s'",
						output.Name,
						name,
					))
				}
			}
		}
	}
}

// addOutputsToScope adds named output parameters to the function's scope.
// The output types are already collected in fn.Type.Outputs by CollectDeclarations.
func addOutputsToScope[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	outputType parser.IOutputTypeContext,
	scope *symbol.Symbol,
) {
	if outputType == nil {
		return
	}

	// Case 1: Single named output without parens (e.g., "result f64")
	if identifier := outputType.IDENTIFIER(); identifier != nil &&
		outputType.Type_() != nil {
		outputName := identifier.GetText()
		outputTypeVal := inferType(ctx, outputType.Type_())
		if _, err := scope.Add(ctx, symbol.Symbol{
			Name: outputName,
			Kind: symbol.KindOutput,
			Type: outputTypeVal,
			AST:  outputType,
		}); err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, outputType))
		}
		return
	}

	// Case 2: Unnamed single output (e.g., "f64") - nothing to add to scope
	if typeCtx := outputType.Type_(); typeCtx != nil {
		return
	}

	// Case 3: Multiple or parenthesized outputs (e.g., "(result f64)" or "(a f64, b
	// f64)")
	if multiOutputBlock := outputType.MultiOutputBlock(); multiOutputBlock != nil {
		for _, namedOutput := range multiOutputBlock.AllNamedOutput() {
			outputName := namedOutput.IDENTIFIER().GetText()
			var outputTypeVal types.Type
			if typeCtx := namedOutput.Type_(); typeCtx != nil {
				outputTypeVal = inferType(ctx, typeCtx)
			}
			if _, err := scope.Add(ctx, symbol.Symbol{
				Name: outputName,
				Kind: symbol.KindOutput,
				Type: outputTypeVal,
				AST:  namedOutput,
			}); err != nil {
				ctx.Diagnostics.Add(diagnostics.Error(err, namedOutput))
			}
		}
	}
}

func checkOutputAssignedInBlock(block parser.IBlockContext, outputName string) bool {
	if block == nil {
		return false
	}
	for _, stmt := range block.AllStatement() {
		if assignment := stmt.Assignment(); assignment != nil &&
			parser.AssignmentName(assignment) == (parser.Name{Head: outputName}) {
			return true
		}
		if ifStmt := stmt.IfStatement(); ifStmt != nil &&
			checkOutputAssignedInIfStmt(ifStmt, outputName) {
			return true
		}
		if forStmt := stmt.ForStatement(); forStmt != nil &&
			checkOutputAssignedInBlock(forStmt.Block(), outputName) {
			return true
		}
	}
	return false
}

func checkOutputAssignedInIfStmt(
	ifStmt parser.IIfStatementContext,
	outputName string,
) bool {
	if checkOutputAssignedInBlock(ifStmt.Block(), outputName) {
		return true
	}
	for _, elseIf := range ifStmt.AllElseIfClause() {
		if checkOutputAssignedInBlock(elseIf.Block(), outputName) {
			return true
		}
	}
	if elseClause := ifStmt.ElseClause(); elseClause != nil {
		return checkOutputAssignedInBlock(elseClause.Block(), outputName)
	}
	return false
}

// addTriggersToScope adds trigger parameters to the function's scope.
// The trigger types are already collected in fn.Type.Inputs by CollectDeclarations.
func addTriggersToScope(
	ctx acontext.Context[parser.ITriggerListContext],
) {
	if ctx.AST == nil {
		return
	}

	for _, trigger := range ctx.AST.AllTrigger() {
		var triggerType types.Type
		if typeCtx := trigger.Type_(); typeCtx != nil {
			triggerType = inferType(ctx, typeCtx)
		}
		triggerName := trigger.IDENTIFIER().GetText()

		var defaultValue any
		if lit := trigger.Literal(); lit != nil {
			value, err := parseDefault(lit, triggerType)
			if err != nil {
				ctx.Diagnostics.Add(invalidDefault(err, "parameter", triggerName, lit))
			} else {
				defaultValue = value.Value
			}
		}

		if _, err := ctx.Scope.Add(ctx, symbol.Symbol{
			Name:         triggerName,
			Kind:         symbol.KindInput,
			Type:         triggerType,
			AST:          trigger,
			DefaultValue: defaultValue,
		}); err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, trigger))
		}
	}
}

func blockAlwaysReturns(block parser.IBlockContext) bool {
	if block == nil {
		return false
	}
	statements := block.AllStatement()
	for _, statement := range slices.Backward(statements) {
		if statement.ReturnStatement() != nil {
			return true
		}
		if ifStmt := statement.IfStatement(); ifStmt != nil &&
			ifStmtAlwaysReturns(ifStmt) {
			return true
		}
	}
	return false
}

func ifStmtAlwaysReturns(ifStmt parser.IIfStatementContext) bool {
	if ifStmt.ElseClause() == nil || !blockAlwaysReturns(ifStmt.Block()) {
		return false
	}
	for _, elseIf := range ifStmt.AllElseIfClause() {
		if !blockAlwaysReturns(elseIf.Block()) {
			return false
		}
	}
	return blockAlwaysReturns(ifStmt.ElseClause().Block())
}

// AddInputsToScope adds each input of inputList to scope as an input symbol.
func AddInputsToScope[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	inputList parser.IInputListContext,
	scope *symbol.Symbol,
) {
	if inputList == nil {
		return
	}
	for _, cfg := range inputList.AllInput() {
		inputName := cfg.IDENTIFIER().GetText()
		if cfg.StructType() != nil {
			addStructInput(ctx, cfg, scope)
			continue
		}
		inputType := inferInputType(ctx, cfg)

		var defaultValue any
		if lit := cfg.Literal(); lit != nil && cfg.BodyType() == nil {
			value, err := parseDefault(lit, inputType)
			if err != nil {
				ctx.Diagnostics.Add(
					invalidDefault(err, "input parameter", inputName, lit),
				)
			} else {
				defaultValue = value.Value
			}
		}

		if _, err := scope.Add(ctx, symbol.Symbol{
			Name:         inputName,
			Kind:         symbol.KindInput,
			Type:         inputType,
			AST:          cfg,
			DefaultValue: defaultValue,
		}); err != nil {
			ctx.Diagnostics.Add(diagnostics.Error(err, cfg))
		}
	}
}

// addStructInput adds the struct parameter cfg and each field that scope takes of it.
func addStructInput[T antlr.ParserRuleContext](
	ctx acontext.Context[T],
	cfg parser.IInputContext,
	scope *symbol.Symbol,
) {
	name := cfg.IDENTIFIER().GetText()
	param, _ := scope.Type.Inputs.Get(name)
	n := parser.IdentifierName(cfg.StructType().Identifier())
	// The declaration of the parameter reports a name that is not a struct.
	decl, err := ctx.Scope.ResolveMember(ctx, n.Head, n.Tail)
	if err != nil || decl.Kind != symbol.KindStruct {
		return
	}
	var fieldErrs []error
	for _, field := range param.Type.Inputs {
		if _, err := scope.Add(ctx, symbol.Symbol{
			Name: symbol.FieldName(name, field.Name),
			Kind: symbol.KindInput,
			Type: field.Type,
			AST:  cfg,
		}); err != nil {
			fieldErrs = append(fieldErrs, err)
		}
	}
	// A clash of the name of the parameter gives one error, with no error for a field.
	if _, err := scope.Add(ctx, symbol.Symbol{
		Name:   name,
		Kind:   symbol.KindInput,
		Type:   param.Type,
		Struct: decl,
		AST:    cfg,
	}); err != nil {
		ctx.Diagnostics.Add(diagnostics.Error(err, cfg))
		return
	}
	for _, err := range fieldErrs {
		ctx.Diagnostics.Add(diagnostics.Error(err, cfg))
	}
}

// parseDefault returns the default value lit of a parameter of type t.
func parseDefault(
	lit parser.ILiteralContext,
	t types.Type,
) (literal.ParsedValue, error) {
	if num := lit.NumericLiteral(); num != nil && num.IDENTIFIER() != nil {
		unit, ok := units.Resolve(num.IDENTIFIER().GetText())
		if ok && types.UnitsReciprocal(unit, t.Unit) {
			return literal.ParsedValue{}, codes.DimensionMismatch.Errorf(
				"cannot write %s to a time span in %s", unit.Name, t.Unit.Name,
			)
		}
	}
	return literal.Parse(lit, t)
}

// invalidDefault reports a default value of a parameter that does not parse. param
// names the kind of parameter.
func invalidDefault(
	err error,
	param, name string,
	lit antlr.ParserRuleContext,
) diagnostics.Diagnostic {
	if errors.Is(err, literal.ErrTruncated) {
		return codes.InvalidLiteral.Atf(
			lit,
			"default value of %s %s would be truncated",
			param,
			name,
		)
	}
	return diagnostics.Error(
		errors.Wrapf(err, "invalid default value for %s %s", param, name),
		lit,
	)
}
