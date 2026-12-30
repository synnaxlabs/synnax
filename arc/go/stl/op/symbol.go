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

func comparison(name, sign string) *symbol.Symbol {
	constraint := types.NumericConstraint()
	return binaryOp(
		name,
		sign,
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

// NewSymbols returns a fresh slice of the ambient symbols of the operators. They are
// Internal: a graph makes a node of one, and source writes the operator.
func NewSymbols() []*symbol.Symbol {
	return []*symbol.Symbol{
		comparison(geSymbolName, ">="),
		comparison(gtSymbolName, ">"),
		comparison(leSymbolName, "<="),
		comparison(ltSymbolName, "<"),
		comparison(eqSymbolName, "=="),
		comparison(neSymbolName, "!="),
		logical(andSymbolName),
		logical(orSymbolName),
		not(notSymbolName),
	}
}
