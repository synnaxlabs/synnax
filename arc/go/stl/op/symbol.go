// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package op

import (
	"fmt"

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
)

// binaryOp returns the function that the compiler and graphs make a node of for the
// operator sign.
func binaryOp(name, sign string, inputs, outputs types.Params) *symbol.Symbol {
	return &symbol.Symbol{
		Name:     name,
		Kind:     symbol.KindFunction,
		Exec:     symbol.ExecFlow,
		Internal: true,
		Instead:  "write the operator: `a " + sign + " b`",
		Type: types.Function(types.FunctionProperties{
			Inputs:  inputs,
			Outputs: outputs,
		}),
		Trigger: symbol.TriggerInput(ir.LHSInputParam),
	}
}

func comparison(name string) *symbol.Symbol {
	constraint := types.NumericConstraint()
	return binaryOp(
		name,
		signs[name],
		types.Params{
			{Name: ir.LHSInputParam, Type: types.Variable("T", &constraint)},
			{Name: ir.RHSInputParam, Type: types.Variable("T", &constraint)},
		},
		types.Params{{Name: ir.DefaultOutputParam, Type: types.Bool()}},
	)
}

func logical(name string) *symbol.Symbol {
	return binaryOp(
		name,
		name,
		types.Params{
			{Name: ir.LHSInputParam, Type: types.Bool()},
			{Name: ir.RHSInputParam, Type: types.Bool()},
		},
		types.Params{{Name: ir.DefaultOutputParam, Type: types.Bool()}},
	)
}

func not(name string) *symbol.Symbol {
	return &symbol.Symbol{
		Name:     name,
		Kind:     symbol.KindFunction,
		Exec:     symbol.ExecFlow,
		Internal: true,
		Instead:  "write the operator: `not a`",
		Type: types.Function(types.FunctionProperties{
			Inputs:  types.Params{{Name: ir.DefaultInputParam, Type: types.Bool()}},
			Outputs: types.Params{{Name: ir.DefaultOutputParam, Type: types.Bool()}},
		}),
		Trigger: symbol.TriggerInput(ir.DefaultInputParam),
	}
}

const (
	geSymbolName  = "ge"
	gtSymbolName  = "gt"
	leSymbolName  = "le"
	ltSymbolName  = "lt"
	eqSymbolName  = "eq"
	neSymbolName  = "ne"
	andSymbolName = "and"
	orSymbolName  = "or"
	notSymbolName = "not"
)

// signs maps the name of each comparison to its operator.
var signs = map[string]string{
	geSymbolName: ">=",
	gtSymbolName: ">",
	leSymbolName: "<=",
	ltSymbolName: "<",
	eqSymbolName: "==",
	neSymbolName: "!=",
}

// IsComparison reports whether name is the name of a function that compares a with b.
func IsComparison(name string) bool {
	_, ok := signs[name]
	return ok
}

// DeclarationName returns a name for the Declaration of the comparison name for typ,
// such as gt_f32.
func DeclarationName(name string, typ types.Type) string {
	return name + "_" + types.WithUnit(typ, nil).String()
}

// Declaration returns a function of Arc text, named as, that gives the result of the
// comparison name for each sample of its trigger, which holds values of type typ. The
// operator in a flow would read only the newest sample of a batch.
func Declaration(name, as string, typ types.Type) string {
	return fmt.Sprintf(
		"func %s(%s %s) {%s %s} bool {\n\treturn %s %s %s\n}",
		as,
		ir.RHSInputParam, typ,
		ir.LHSInputParam, typ,
		ir.LHSInputParam, signs[name], ir.RHSInputParam,
	)
}

// NewSymbols returns a fresh slice of the ambient symbols of the operators. They are
// Internal: a graph makes a node of one, and source writes the operator.
func NewSymbols() []*symbol.Symbol {
	return []*symbol.Symbol{
		comparison(geSymbolName),
		comparison(gtSymbolName),
		comparison(leSymbolName),
		comparison(ltSymbolName),
		comparison(eqSymbolName),
		comparison(neSymbolName),
		logical(andSymbolName),
		logical(orSymbolName),
		not(notSymbolName),
	}
}
