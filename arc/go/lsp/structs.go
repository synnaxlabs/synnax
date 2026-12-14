// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package lsp

import (
	"context"
	"slices"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/x/set"
	"go.lsp.dev/protocol"
)

// structMember returns the struct holder or the struct field that name names, or nil.
func structMember(
	ctx context.Context,
	scope *symbol.Symbol,
	name parser.Name,
) *symbol.Symbol {
	sym, err := scope.ResolveName(ctx, name, symbol.WithoutUsageTracking)
	if err != nil || (!sym.IsField() && !sym.HoldsStruct()) {
		return nil
	}
	return sym
}

// fieldDeclaration returns the node that declares the field sym in its struct, or nil.
func fieldDeclaration(sym *symbol.Symbol) parser.IStructFieldContext {
	if !sym.IsField() {
		return nil
	}
	head, name, _ := strings.Cut(sym.Name, ".")
	decl := sym.Parent.FindChild(head).Struct
	ast, ok := decl.AST.(parser.IStructDeclarationContext)
	// The declaration of a struct of a module is in the text of the module.
	if !ok || decl.Root() != sym.Root() {
		return nil
	}
	for _, field := range ast.AllStructField() {
		if field.IDENTIFIER().GetText() == name {
			return field
		}
	}
	return nil
}

// structSource returns the declaration of the struct decl, one field for each line.
func structSource(decl *symbol.Symbol) string {
	var b strings.Builder
	b.WriteString("struct " + decl.Name + " {\n")
	for _, field := range decl.Type.Inputs {
		b.WriteString("    " + field.Name + " " + field.Type.String() + ",\n")
	}
	b.WriteString("}")
	return b.String()
}

// structFieldCompletions returns the fields of the struct that holder names, if any.
func structFieldCompletions(
	ctx context.Context,
	doc *document,
	holder, prefix string,
	replace protocol.Range,
) ([]protocol.CompletionItem, bool) {
	scope := doc.findScopeAtPosition(replace.End)
	if scope == nil {
		return nil, false
	}
	head, tail, _ := strings.Cut(holder, ".")
	sym, err := scope.ResolveName(
		ctx, parser.Name{Head: head, Tail: tail}, symbol.WithoutUsageTracking,
	)
	if err != nil || !sym.HoldsStruct() {
		return nil, false
	}
	var items []protocol.CompletionItem
	for _, field := range sym.Struct.Type.Inputs {
		if !strings.HasPrefix(field.Name, prefix) {
			continue
		}
		name := holder + "." + field.Name
		items = append(items, protocol.CompletionItem{
			Label:      field.Name,
			Kind:       protocol.CompletionItemKindField,
			Detail:     optStr(field.Type.String()),
			FilterText: protocol.NewOptional(name),
			TextEdit:   &protocol.TextEdit{Range: replace, NewText: name},
		})
	}
	return items, true
}

// structTypeCompletions returns each struct that a parameter at pos can take.
func structTypeCompletions(
	doc *document,
	prefix string,
	pos protocol.Position,
) []protocol.CompletionItem {
	if doc.IR.Symbols == nil {
		return nil
	}
	var items []protocol.CompletionItem
	for _, sym := range doc.findScopeAtPosition(pos).Root().Children() {
		if sym.Kind == symbol.KindStruct && strings.HasPrefix(sym.Name, prefix) {
			items = append(items, protocol.CompletionItem{
				Label:  sym.Name,
				Kind:   protocol.CompletionItemKindStruct,
				Detail: optStr("struct"),
			})
		}
	}
	return items
}

// structIdents returns the index of each struct keyword and each field name in tokens.
func structIdents(tokens []antlr.Token) (keywords, fields set.Set[int]) {
	const (
		other = iota
		declaration
		value
	)
	keywords, fields = make(set.Set[int]), make(set.Set[int])
	marked := slices.Clone(tokens)
	parser.MarkStructBraces(marked)
	// visible holds the index of each token that the parser reads.
	var visible []int
	for i, t := range tokens {
		if t.GetChannel() == antlr.TokenDefaultChannel {
			visible = append(visible, i)
		}
	}
	typeOf := func(v int) int {
		if v < 0 || v >= len(visible) {
			return antlr.TokenInvalidType
		}
		return tokens[visible[v]].GetTokenType()
	}
	var open []int
	for v, idx := range visible {
		switch tokens[idx].GetTokenType() {
		case parser.ArcLexerLBRACE:
			kind := other
			if marked[idx].GetTokenType() == parser.ArcParserSTRUCT_LBRACE {
				kind = value
			} else if typeOf(v-1) == parser.ArcLexerIDENTIFIER &&
				typeOf(v-2) == parser.ArcLexerIDENTIFIER &&
				tokens[visible[v-2]].GetText() == "struct" {
				kind = declaration
				keywords.Add(visible[v-2])
			}
			open = append(open, kind)
		case parser.ArcLexerLPAREN, parser.ArcLexerLBRACKET:
			open = append(open, other)
		case parser.ArcLexerRBRACE, parser.ArcLexerRPAREN, parser.ArcLexerRBRACKET:
			if len(open) > 0 {
				open = open[:len(open)-1]
			}
		case parser.ArcLexerIDENTIFIER:
			if len(open) == 0 {
				continue
			}
			inValue := open[len(open)-1] == value &&
				typeOf(v+1) == parser.ArcLexerASSIGN &&
				(typeOf(v-1) == parser.ArcLexerLBRACE ||
					typeOf(v-1) == parser.ArcLexerCOMMA)
			inDeclaration := open[len(open)-1] == declaration &&
				isTypeToken(typeOf(v+1))
			if inValue || inDeclaration {
				fields.Add(idx)
			}
		}
	}
	return keywords, fields
}
