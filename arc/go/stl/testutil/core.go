// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
)

// NewCoreModules returns stand-ins for the modules that the Core adds to the standard
// library. Their members have the signatures of the real ones but no argument checks.
// A spec of the Core's Arc service compares the two.
func NewCoreModules() []*symbol.Symbol {
	str := types.String()
	optional := func(name string) types.Param {
		return types.Param{Name: name, Type: str, Value: ""}
	}
	key := types.Params{{Name: ir.DefaultOutputParam, Type: str}}
	return []*symbol.Symbol{
		newCoreModule("status", newCoreMember("set", symbol.ExecBoth, key, types.Params{
			optional("key_or_name"), optional("message"), optional("variant"),
		})),
		newCoreModule(
			"program",
			newCoreMember("exit", symbol.ExecFlow, nil, types.Params{
				optional("message"), optional("variant"),
			}),
		),
		newCoreModule(
			"ranges",
			newCoreMember("create", symbol.ExecBoth, key, types.Params{
				{Name: "name", Type: str}, optional("parent"), optional("color"),
			}),
			newCoreMember("end", symbol.ExecBoth, key, types.Params{
				{Name: "key", Type: str},
			}),
		),
	}
}

func newCoreModule(name string, members ...*symbol.Symbol) *symbol.Symbol {
	mod := &symbol.Symbol{Name: name, Kind: symbol.KindModule}
	for _, member := range members {
		mod.AddChild(member)
	}
	return mod
}

func newCoreMember(
	name string,
	exec symbol.ExecContext,
	outputs, inputs types.Params,
) *symbol.Symbol {
	return &symbol.Symbol{
		Name:    name,
		Kind:    symbol.KindFunction,
		Exec:    exec,
		Trigger: symbol.TriggerOnly,
		Type: types.Function(
			types.FunctionProperties{Inputs: inputs, Outputs: outputs},
		),
	}
}
