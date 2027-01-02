// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package arc is the top-level Arc compiler entry point. CompileText and
// CompileGraph orchestrate parse → analyze → compile against a caller-
// supplied root scope. Callers are responsible for building the root
// (STL symbols, cluster channels, dynamic resolvers) via symbol.NewRoot.
package arc

import (
	"context"

	"github.com/synnaxlabs/arc/compiler"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/program"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/x/diagnostics"
)

type (
	IR             = ir.IR
	Node           = ir.Node
	SymbolResolver = symbol.Resolver
	Graph          = graph.Graph
	Text           = text.Text
	Program        = program.Program
)

// CompileGraph parses, analyzes, and compiles a graph-mode program
// against root. root must have its ambient prelude populated by the
// caller. Graph mode auto-imports modules; callers do not need to call
// symbol.AutoImportModules themselves — CompileGraph does it.
func CompileGraph(
	ctx context.Context,
	g Graph,
	root *symbol.Symbol,
) (Program, error) {
	graphWithAST, err := graph.Parse(g)
	if err != nil {
		return Program{}, err
	}
	symbol.AutoImportModules(root)
	inter, diagnostics := graph.Analyze(ctx, graphWithAST, root)
	if !diagnostics.Ok() {
		return Program{}, diagnostics
	}
	output, cErr := compiler.Compile(ctx, inter)
	if cErr != nil {
		return Program{}, cErr
	}
	return Program{IR: inter, Output: output}, nil
}

// CompileText parses, analyzes, and compiles a text-mode program against
// root. root must have its ambient prelude populated by the caller.
func CompileText(
	ctx context.Context,
	t Text,
	root *symbol.Symbol,
) (Program, error) {
	return compileText(ctx, t, root, text.Analyze)
}

// CompileModule parses, analyzes, and compiles the module t on its own, against root,
// with the code of each module that it reads. root must have its ambient prelude
// populated by the caller.
func CompileModule(
	ctx context.Context,
	t Text,
	root *symbol.Symbol,
) (Program, error) {
	return compileText(ctx, t, root, text.AnalyzeLinkedModule)
}

func compileText(
	ctx context.Context,
	t Text,
	root *symbol.Symbol,
	analyze func(
		context.Context, Text, *symbol.Symbol, ...parser.Config,
	) (ir.IR, *diagnostics.Diagnostics),
) (Program, error) {
	textWithAST, parseDiag := text.Parse(t)
	if textWithAST.AST == nil {
		return Program{}, parseDiag
	}
	inter, diag := analyze(ctx, textWithAST, root)
	if parseDiag != nil {
		diag.Merge(*parseDiag)
	}
	if !diag.Ok() {
		return Program{}, diag
	}
	output, cErr := compiler.Compile(ctx, inter)
	if cErr != nil {
		return Program{}, cErr
	}
	return Program{IR: inter, Output: output}, nil
}
