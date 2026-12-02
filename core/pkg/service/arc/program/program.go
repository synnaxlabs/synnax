// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package program provides the Arc program module, whose program.exit node stops the
// task of a program with a final status.
package program

import (
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/runtime/node"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	arcstatus "github.com/synnaxlabs/synnax/pkg/service/arc/status"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/lsp/doc"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
	"github.com/synnaxlabs/x/zyn"
)

const (
	moduleName = "program"
	exitName   = "exit"
)

var (
	moduleDoc = doc.New(
		doc.Paragraph("Controls the task that runs the program."),
	)
	exitDoc = doc.New(
		doc.Paragraph(
			"Stops the task that runs the program. Writes from the same cycle reach "+
				"readers first, and the task then releases control of its channels.",
		),
		doc.Divider(),
		doc.Code("arc", "burn_done => program.exit(message=\"Burn complete\")"),
		doc.Divider(),
		doc.Paragraph(
			"The message and variant set the final status of the task. Use => to stop "+
				"only on a truthy value: -> stops on every value, false included.",
		),
	)
)

// NewSymbols returns a fresh slice of ambient prelude symbols this package
// contributes: the program module with its sole program.exit member.
func NewSymbols() []*symbol.Symbol {
	mod := &symbol.Symbol{Name: moduleName, Kind: symbol.KindModule, Doc: moduleDoc}
	mod.AddChild(&symbol.Symbol{
		Name: exitName,
		Kind: symbol.KindFunction,
		Exec: symbol.ExecFlow,
		Type: types.Function(types.FunctionProperties{
			Inputs: types.Params{
				{Name: "message", Type: types.String(), Value: ""},
				{Name: "variant", Type: types.String(), Value: ""},
			},
		}),
		Trigger:          symbol.TriggerOnly,
		Doc:              exitDoc,
		AnalyzeArguments: analyzeExitArguments,
	})
	return []*symbol.Symbol{mod}
}

// exitVariantIndex is the position of variant among the exit arguments.
const exitVariantIndex = 1

func analyzeExitArguments(diags *diagnostics.Diagnostics, args []symbol.Argument) {
	for _, arg := range args {
		if arg.Name != "variant" && (arg.Name != "" || arg.Index != exitVariantIndex) {
			continue
		}
		// An empty variant asks for the default, as when the call leaves it out.
		if lit := parser.GetLiteral(arg.Expr); lit != nil && lit.GetText() == `""` {
			return
		}
		arcstatus.CheckVariantLiteral(diags, arg.Expr)
		return
	}
}

// Exit is the stop that a program.exit call asks for.
type Exit struct {
	// Message is the message of the final task status. It is empty when the call sets
	// none.
	Message string
	// Variant is the variant of the final task status. It is empty when the call sets
	// none.
	Variant status.Variant
}

// ExitState holds the first exit that a program asks for. The runtime reads it after
// each cycle. It is not safe for concurrent use.
type ExitState struct{ exit *Exit }

// Requested returns the first exit that the program asked for, and false when the
// program asked for none.
func (s *ExitState) Requested() (Exit, bool) {
	if s.exit == nil {
		return Exit{}, false
	}
	return *s.exit, true
}

func (s *ExitState) request(e Exit) {
	if s.exit == nil {
		s.exit = &e
	}
}

// ModuleConfig wires the Arc program module into a runtime.
type ModuleConfig struct {
	// Exit receives the exit that the program asks for.
	Exit *ExitState
}

type module struct{ exit *ExitState }

// NewModule returns the node factory of the program module.
func NewModule(cfg ModuleConfig) (node.Factory, error) {
	v := validate.New("arc.program")
	v.NotNil("exit", cfg.Exit)
	if err := v.Error(); err != nil {
		return nil, err
	}
	return &module{exit: cfg.Exit}, nil
}

func (m *module) ModuleName() string { return moduleName }

var exitSchema = zyn.Object(map[string]zyn.Schema{
	"message": zyn.String(),
	"variant": zyn.String(),
})

func (m *module) Create(cfg node.Config) (node.Node, error) {
	if cfg.Node.Type != exitName {
		return nil, query.ErrNotFound
	}
	if err := exitSchema.Validate(cfg.Node.Inputs.ValueMap()); err != nil {
		return nil, errors.Wrap(err, "program.exit inputs")
	}
	return &exitNode{State: cfg.State, exit: m.exit}, nil
}

type exitNode struct {
	*node.State
	exit *ExitState
}

func (n *exitNode) Next(node.Context) {
	n.exit.request(Exit{
		Message: n.StringInput("message"),
		Variant: status.Variant(n.StringInput("variant")),
	})
}
