// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package function

import (
	"regexp"

	"github.com/antlr4-go/antlr/v4"
	"github.com/samber/lo"
	acontext "github.com/synnaxlabs/arc/analyzer/context"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/set"
)

// passedStruct is a call in a function that passes one of its struct parameters on.
type passedStruct struct {
	// param is the struct parameter that the call passes.
	param string
	// callee is the name of the function that the call calls.
	callee parser.Name
	// index is the position of the argument in the call.
	index int
}

// narrowStructParams keeps only the fields that each function uses of a struct.
func narrowStructParams(ctx acontext.Context[parser.IProgramContext]) {
	used, passes := structFieldUse(ctx)
	for changed := true; changed; {
		changed = false
		for fn, calls := range passes {
			for _, call := range calls {
				for _, field := range calleeFields(ctx, call, used) {
					if !used[fn][call.param].Contains(field) {
						used[fn][call.param].Add(field)
						changed = true
					}
				}
			}
		}
	}
	for fn, fields := range used {
		for i, param := range fn.Type.Inputs {
			if names, ok := fields[param.Name]; ok {
				fn.Type.Inputs[i].Type = types.Struct(param.Type.Name, lo.Filter(
					param.Type.Inputs,
					func(f types.Param, _ int) bool { return names.Contains(f.Name) },
				))
			}
		}
	}
}

// structFieldUse returns the fields that each function names and the structs it passes.
func structFieldUse(ctx acontext.Context[parser.IProgramContext]) (
	map[*symbol.Symbol]map[string]set.Set[string],
	map[*symbol.Symbol][]passedStruct,
) {
	var (
		used   = make(map[*symbol.Symbol]map[string]set.Set[string])
		passes = make(map[*symbol.Symbol][]passedStruct)
	)
	for _, item := range ctx.AST.AllTopLevelItem() {
		decl := item.FunctionDeclaration()
		if decl == nil || decl.Block() == nil {
			continue
		}
		fn := ctx.Scope.FindChild(decl.IDENTIFIER().GetText())
		if fn == nil || fn.AST != decl {
			continue
		}
		fields := make(map[string]set.Set[string])
		for _, param := range fn.Type.Inputs {
			if param.Type.Kind == types.KindStruct {
				fields[param.Name] = namedFields(decl.Block(), param.Name)
			}
		}
		if len(fields) > 0 {
			used[fn], passes[fn] = fields, passedStructs(decl.Block(), fields)
		}
	}
	return used, passes
}

// calleeFields returns the fields that the function that call calls uses of the struct.
func calleeFields(
	ctx acontext.Context[parser.IProgramContext],
	call passedStruct,
	used map[*symbol.Symbol]map[string]set.Set[string],
) []string {
	callee, err := ctx.Scope.ResolveMember(ctx, call.callee.Head, call.callee.Tail)
	if err != nil || callee.Kind != symbol.KindFunction ||
		call.index >= len(callee.Type.Inputs) {
		return nil
	}
	param := callee.Type.Inputs[call.index]
	if param.Type.Kind != types.KindStruct {
		return nil
	}
	// A function of this program is not narrow yet, so its fields are in used.
	if fields, ok := used[callee]; ok {
		return fields[param.Name].Slice()
	}
	return lo.Map(
		param.Type.Inputs,
		func(f types.Param, _ int) string { return f.Name },
	)
}

// namedFields returns each field of the struct parameter param that node names.
func namedFields(node antlr.Tree, param string) set.Set[string] {
	var (
		fields = set.New[string]()
		tokens []antlr.Token
		inText = regexp.MustCompile(
			`\b` + regexp.QuoteMeta(param) + `\.([A-Za-z_][A-Za-z0-9_]*)`,
		)
	)
	walk(node, func(n antlr.Tree) {
		if terminal, ok := n.(antlr.TerminalNode); ok {
			tokens = append(tokens, terminal.GetSymbol())
		}
	})
	for i, tok := range tokens {
		switch tok.GetTokenType() {
		case parser.ArcLexerSTR_LITERAL, parser.ArcLexerSTR_LITERAL_MULTI:
			// A format string names a field inside its text.
			for _, match := range inText.FindAllStringSubmatch(tok.GetText(), -1) {
				fields.Add(match[1])
			}
		case parser.ArcLexerIDENTIFIER:
			if tok.GetText() == param && i+2 < len(tokens) &&
				tokens[i+1].GetTokenType() == parser.ArcLexerDOT &&
				tokens[i+2].GetTokenType() == parser.ArcLexerIDENTIFIER {
				fields.Add(tokens[i+2].GetText())
			}
		}
	}
	return fields
}

// passedStructs returns each call in node that passes one of the struct parameters on.
func passedStructs(node antlr.Tree, params map[string]set.Set[string]) []passedStruct {
	var passes []passedStruct
	walk(node, func(n antlr.Tree) {
		postfix, ok := n.(parser.IPostfixExpressionContext)
		if !ok || len(postfix.AllFunctionCallSuffix()) == 0 {
			return
		}
		callee := parser.PrimaryName(postfix.PrimaryExpression())
		args := postfix.FunctionCallSuffix(0).ArgumentList()
		if callee.Head == "" || args == nil {
			return
		}
		for i, expr := range args.AllExpression() {
			name := parser.ExpressionName(parser.Unparen(expr))
			if _, isParam := params[name.Head]; isParam && name.Tail == "" {
				passes = append(
					passes, passedStruct{param: name.Head, callee: callee, index: i},
				)
			}
		}
	})
	return passes
}

// walk calls visit for node and for each node below it.
func walk(node antlr.Tree, visit func(antlr.Tree)) {
	visit(node)
	for _, child := range node.GetChildren() {
		walk(child, visit)
	}
}
