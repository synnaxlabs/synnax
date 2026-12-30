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
	"fmt"
	"slices"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/formatter"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	lsp "github.com/synnaxlabs/x/lsp"
	"github.com/synnaxlabs/x/set"
	"go.lsp.dev/protocol"
	"go.uber.org/zap"
)

type completionCategory int

const (
	categoryType completionCategory = 1 << iota
	categoryTopLevelKeyword
	categoryFunctionKeyword
	categoryFunction
	categoryUnit
	categoryValue
	categorySequenceKeyword
	categoryStageKeyword
)

type completionInfo struct {
	Label        string
	Detail       string
	Doc          string
	Insert       string
	InsertFormat protocol.InsertTextFormat
	Kind         protocol.CompletionItemKind
	Category     completionCategory
}

var completions = []completionInfo{
	{
		Label:    parser.LiteralI8,
		Detail:   "Signed 8-bit integer",
		Doc:      "Range: -128 to 127",
		Kind:     protocol.CompletionItemKindClass,
		Category: categoryType,
	},
	{
		Label:    parser.LiteralU8,
		Detail:   "Unsigned 8-bit integer",
		Doc:      "Range: 0 to 255",
		Kind:     protocol.CompletionItemKindClass,
		Category: categoryType,
	},
	{
		Label:    parser.LiteralI16,
		Detail:   "Signed 16-bit integer",
		Doc:      "Range: -32768 to 32767",
		Kind:     protocol.CompletionItemKindClass,
		Category: categoryType,
	},
	{
		Label:    parser.LiteralU16,
		Detail:   "Unsigned 16-bit integer",
		Doc:      "Range: 0 to 65535",
		Kind:     protocol.CompletionItemKindClass,
		Category: categoryType,
	},
	{
		Label:    parser.LiteralI32,
		Detail:   "Signed 32-bit integer",
		Doc:      "Range: -2147483648 to 2147483647",
		Kind:     protocol.CompletionItemKindClass,
		Category: categoryType,
	},
	{
		Label:    parser.LiteralU32,
		Detail:   "Unsigned 32-bit integer",
		Doc:      "Range: 0 to 4294967295",
		Kind:     protocol.CompletionItemKindClass,
		Category: categoryType,
	},
	{
		Label:    parser.LiteralI64,
		Detail:   "Signed 64-bit integer",
		Doc:      "Range: -9223372036854775808 to 9223372036854775807",
		Kind:     protocol.CompletionItemKindClass,
		Category: categoryType,
	},
	{
		Label:    parser.LiteralU64,
		Detail:   "Unsigned 64-bit integer",
		Doc:      "Range: 0 to 18446744073709551615",
		Kind:     protocol.CompletionItemKindClass,
		Category: categoryType,
	},
	{
		Label:    parser.LiteralF32,
		Detail:   "32-bit float",
		Doc:      "Single precision floating point",
		Kind:     protocol.CompletionItemKindClass,
		Category: categoryType,
	},
	{
		Label:    parser.LiteralF64,
		Detail:   "64-bit float",
		Kind:     protocol.CompletionItemKindClass,
		Category: categoryType,
	},
	{
		Label:    parser.LiteralSTR,
		Detail:   "String type",
		Doc:      "Immutable UTF-8 string",
		Kind:     protocol.CompletionItemKindClass,
		Category: categoryType,
	},
	{
		Label:    parser.LiteralBOOL,
		Detail:   "Boolean type",
		Doc:      "true or false",
		Kind:     protocol.CompletionItemKindClass,
		Category: categoryType,
	},
	{
		Label:    parser.LiteralTRUE,
		Detail:   "Boolean true",
		Kind:     protocol.CompletionItemKindConstant,
		Category: categoryValue,
	},
	{
		Label:    parser.LiteralFALSE,
		Detail:   "Boolean false",
		Kind:     protocol.CompletionItemKindConstant,
		Category: categoryValue,
	},
	{
		Label:    parser.LiteralSERIES,
		Detail:   "Series type",
		Doc:      "Homogeneous array of values",
		Kind:     protocol.CompletionItemKindClass,
		Category: categoryType,
	},
	{
		Label:    parser.LiteralCHAN,
		Detail:   "Channel type",
		Doc:      "Communication channel",
		Kind:     protocol.CompletionItemKindClass,
		Category: categoryType,
	},
	{
		Label:        "len",
		Detail:       "len(series) i64",
		Doc:          "Returns the length of a series",
		Insert:       "len($0)",
		Kind:         protocol.CompletionItemKindFunction,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categoryFunction | categoryValue,
	},
	{
		Label:        "time.now",
		Detail:       "time.now() timestamp",
		Doc:          "Returns the current timestamp",
		Insert:       "time.now()",
		Kind:         protocol.CompletionItemKindFunction,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categoryFunction | categoryValue,
	},
	{
		Label:    "ns",
		Detail:   "Nanoseconds",
		Doc:      "1/1000000000 seconds",
		Insert:   "ns",
		Kind:     protocol.CompletionItemKindUnit,
		Category: categoryUnit | categoryValue,
	},
	{
		Label:    "us",
		Detail:   "Microseconds",
		Doc:      "1/1000000 seconds",
		Insert:   "us",
		Kind:     protocol.CompletionItemKindUnit,
		Category: categoryUnit | categoryValue,
	},
	{
		Label:    "ms",
		Detail:   "Milliseconds",
		Doc:      "1/1000 seconds",
		Insert:   "ms",
		Kind:     protocol.CompletionItemKindUnit,
		Category: categoryUnit | categoryValue,
	},
	{
		Label:    "s",
		Detail:   "Seconds",
		Doc:      "1 second",
		Insert:   "s",
		Kind:     protocol.CompletionItemKindUnit,
		Category: categoryUnit | categoryValue,
	},
	{
		Label:    "min",
		Detail:   "Minutes",
		Doc:      "60 seconds",
		Insert:   "min",
		Kind:     protocol.CompletionItemKindUnit,
		Category: categoryUnit | categoryValue,
	},
	{
		Label:    "h",
		Detail:   "Hours",
		Doc:      "1 hour",
		Insert:   "h",
		Kind:     protocol.CompletionItemKindUnit,
		Category: categoryUnit | categoryValue,
	},
	{
		Label:    "d",
		Detail:   "Days",
		Doc:      "24 hours",
		Insert:   "d",
		Kind:     protocol.CompletionItemKindUnit,
		Category: categoryUnit | categoryValue,
	},
	{
		Label:    "hz",
		Detail:   "Hertz",
		Kind:     protocol.CompletionItemKindUnit,
		Category: categoryUnit | categoryValue,
	},
	{
		Label:    "khz",
		Detail:   "Kilohertz",
		Doc:      "1000 hertz",
		Insert:   "khz",
		Kind:     protocol.CompletionItemKindUnit,
		Category: categoryUnit | categoryValue,
	},
	{
		Label:    "mhz",
		Detail:   "Megahertz",
		Doc:      "1000000 hertz",
		Insert:   "mhz",
		Kind:     protocol.CompletionItemKindUnit,
		Category: categoryUnit | categoryValue,
	},
	{
		Label:    "ghz",
		Detail:   "Gigahertz",
		Doc:      "1000000000 hertz",
		Insert:   "ghz",
		Kind:     protocol.CompletionItemKindUnit,
		Category: categoryUnit | categoryValue,
	},
	{
		Label:        parser.LiteralSEQUENCE,
		Detail:       "sequence declaration",
		Doc:          "Declares a sequence (state machine)",
		Insert:       "sequence ${1:name}() {\n\t$0\n}",
		Kind:         protocol.CompletionItemKindKeyword,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categoryTopLevelKeyword,
	},
	{
		Label:        parser.LiteralSEQUENCE,
		Detail:       "sequence declaration",
		Doc:          "Declares a sequence (state machine)",
		Insert:       "sequence ${1:name} {\n\t$0\n}",
		Kind:         protocol.CompletionItemKindKeyword,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categorySequenceKeyword | categoryStageKeyword,
	},
	{
		Label:        parser.LiteralSTAGE,
		Detail:       "stage declaration",
		Doc:          "Declares a stage within a sequence",
		Insert:       "stage ${1:name}() {\n\t$0\n}",
		Kind:         protocol.CompletionItemKindKeyword,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categoryTopLevelKeyword,
	},
	{
		Label:        parser.LiteralSTAGE,
		Detail:       "stage declaration",
		Doc:          "Declares a stage within a sequence",
		Insert:       "stage ${1:name} {\n\t$0\n}",
		Kind:         protocol.CompletionItemKindKeyword,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categorySequenceKeyword | categoryStageKeyword,
	},
	{
		Label:        parser.LiteralNEXT,
		Detail:       "next transition target",
		Doc:          "Goes to the next stage, or completes the sequence from its last step",
		Insert:       "next",
		Kind:         protocol.CompletionItemKindKeyword,
		InsertFormat: protocol.InsertTextFormatPlainText,
		Category:     categoryStageKeyword,
	},
	{
		Label:        parser.LiteralAUTHORITY,
		Detail:       "authority declaration",
		Doc:          "Sets control authority for output channels",
		Insert:       "authority ${1:255}",
		Kind:         protocol.CompletionItemKindKeyword,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categoryTopLevelKeyword,
	},
	{
		Label:        parser.LiteralFUNC,
		Detail:       "func declaration",
		Doc:          "Declares a function",
		Insert:       "func ${1:name}($2) {$3} $4 {\n\t$0\n}",
		Kind:         protocol.CompletionItemKindKeyword,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categoryTopLevelKeyword,
	},
	{
		Label:        parser.LiteralIMPORT,
		Detail:       "import declaration",
		Doc:          "Imports modules so their qualified members can be used",
		Insert:       "import ( ${1:module} )",
		Kind:         protocol.CompletionItemKindKeyword,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categoryTopLevelKeyword,
	},
	{
		Label:        parser.LiteralIF,
		Detail:       "if statement",
		Doc:          "Conditional statement",
		Insert:       "if ${1:condition} {\n\t$0\n}",
		Kind:         protocol.CompletionItemKindKeyword,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categoryFunctionKeyword,
	},
	{
		Label:        parser.LiteralELSE,
		Detail:       "else clause",
		Doc:          "Alternative branch",
		Insert:       "else {\n\t$0\n}",
		Kind:         protocol.CompletionItemKindKeyword,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categoryFunctionKeyword,
	},
	{
		Label:        parser.LiteralELSE + " " + parser.LiteralIF,
		Detail:       "else-if clause",
		Doc:          "Alternative conditional branch",
		Insert:       "else if ${1:condition} {\n\t$0\n}",
		Kind:         protocol.CompletionItemKindKeyword,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categoryFunctionKeyword,
	},
	{
		Label:        parser.LiteralRETURN,
		Detail:       "return statement",
		Doc:          "Returns a value",
		Insert:       "return $0",
		Kind:         protocol.CompletionItemKindKeyword,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categoryFunctionKeyword,
	},
	{
		Label:        parser.LiteralFOR,
		Detail:       "for loop",
		Doc:          "Loop statement",
		Insert:       "for ${1:i} := range(${2:n}) {\n\t$0\n}",
		Kind:         protocol.CompletionItemKindKeyword,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categoryFunctionKeyword,
	},
	{
		Label:        parser.LiteralBREAK,
		Detail:       "break statement",
		Doc:          "Exits the enclosing for loop",
		Insert:       "break",
		Kind:         protocol.CompletionItemKindKeyword,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categoryFunctionKeyword,
	},
	{
		Label:        parser.LiteralCONTINUE,
		Detail:       "continue statement",
		Doc:          "Skips to the next iteration of the enclosing for loop",
		Insert:       "continue",
		Kind:         protocol.CompletionItemKindKeyword,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categoryFunctionKeyword,
	},
	{
		Label:        "range",
		Detail:       "range(end) or range(start, end) or range(start, end, step)",
		Doc:          "Generates a numeric range for iteration",
		Insert:       "range($0)",
		Kind:         protocol.CompletionItemKindFunction,
		InsertFormat: protocol.InsertTextFormatSnippet,
		Category:     categoryFunction | categoryValue,
	},
}

// optStr wraps a string in an Optional, leaving it absent when empty so empty fields
// stay off the wire.
func optStr(s string) protocol.Optional[string] {
	if s == "" {
		return protocol.Optional[string]{}
	}
	return protocol.NewOptional(s)
}

func (s *Server) Completion(
	ctx context.Context,
	params *protocol.CompletionParams,
) (result protocol.CompletionResult, err error) {
	defer s.recoverAnalysis(func(panicErr error) { result, err = nil, panicErr })
	doc, ok := s.getDocument(params.TextDocument.URI)
	if !ok {
		return nil, nil
	}

	line, ok := lsp.GetLine(doc.Content, params.Position.Line)
	if !ok {
		return &protocol.CompletionList{}, nil
	}

	col := lsp.CharacterToByte(line, params.Position.Character)
	start := col
	marks := doc.wordChars(line)
	for start > 0 && (line[start-1] == '.' || marks[start-1]) {
		start--
	}
	prefix := line[start:col]

	items := s.getCompletionItems(ctx, doc, prefix, doc.toRunes(params.Position))
	lines := strings.Split(doc.Content, "\n")
	for _, item := range items {
		if edit, ok := item.TextEdit.(*protocol.TextEdit); ok {
			edit.Range = utf16Range(lines, edit.Range)
		}
	}

	return &protocol.CompletionList{
		IsIncomplete: false,
		Items:        items,
	}, nil
}

func (s *Server) getCompletionItems(
	ctx context.Context,
	doc *document,
	prefix string,
	pos protocol.Position,
) []protocol.CompletionItem {
	cfg := parser.Config{}
	completionCtx := DetectCompletionContext(doc.Content, pos, cfg)

	if completionCtx == ContextComment || completionCtx == ContextNone {
		return []protocol.CompletionItem{}
	}

	// The names that a document can use depend on the record that it edits.
	root, _, err := s.documentRoot(ctx, doc.URI)
	if err != nil {
		s.cfg.L.Error("failed to build the root of a completion", zap.Error(err))
		return []protocol.CompletionItem{}
	}
	if completionCtx == contextImportPath {
		return s.getImportPathCompletions(ctx, doc, prefix, pos, root)
	}

	if completionCtx == contextAuthorityEntry {
		return s.getAuthorityEntryCompletions(ctx, doc, prefix, pos, root)
	}

	// A block document is a func body, so a call in it takes positional arguments.
	if !doc.isBlock() && (completionCtx == ContextInputParamName ||
		completionCtx == ContextInputParamValue) {
		inputInfo := extractInputContext(doc.Content, pos, cfg)
		if inputInfo != nil {
			if completionCtx == ContextInputParamName {
				return s.getInputParamCompletions(ctx, doc, prefix, inputInfo, root)
			}
			return s.getInputValueCompletions(ctx, doc, prefix, inputInfo, root)
		}
	}

	if doc.IR.Symbols == nil && doc.metadata != nil && strings.HasSuffix(prefix, ".") {
		// A trailing dot does not parse, so the text before it gives the symbols.
		if content, ok := withoutDotBefore(doc.Content, pos); ok {
			// The content differs from the document, so it gets its own token cache.
			tokens := &tokenCache{}
			_, doc.IR, _ = s.analyze(ctx, doc.URI, content, *doc.metadata, tokens)
		}
	}
	nesting := detectCursorNesting(doc, pos, cfg)
	if nesting == nestingFunction && afterArrow(doc.Content, pos, cfg) {
		completionCtx = contextWriteTarget
	}
	items := keywordCompletions(allowedCategories(completionCtx, nesting), prefix)
	if completionCtx == ContextTypeAnnotation {
		return append(items, structTypeCompletions(doc, prefix, pos)...)
	}
	return append(
		items,
		symbolCompletions(
			ctx, doc, root, prefix, pos, nesting, completionCtx, cfg,
		)...,
	)
}

func symbolCompletions(
	ctx context.Context,
	doc *document,
	root *symbol.Symbol,
	prefix string,
	pos protocol.Position,
	nesting nestingKind,
	completionCtx CompletionContext,
	cfg parser.Config,
) []protocol.CompletionItem {
	writes := completionCtx == contextWriteTarget
	// A flow expression can call a WASM function, so only a func body filters.
	var execFilter symbol.ExecContext
	if nesting == nestingFunction {
		execFilter = symbol.ExecWASM
	}
	moduleName, memberPrefix, qualified := strings.CutLast(prefix, ".")
	replace := protocol.Range{
		Start: protocol.Position{
			Line:      pos.Line,
			Character: pos.Character - uint32(len(prefix)),
		},
		End: pos,
	}
	if qualified {
		if items, ok := structFieldCompletions(
			ctx, doc, moduleName, memberPrefix, replace, writes,
		); ok {
			return items
		}
		if writes {
			return nil
		}
		if items, ok := copyMemberCompletions(
			ctx, doc, moduleName, memberPrefix, replace,
		); ok {
			return items
		}
		return qualifiedCompletions(
			ctx, doc, root, moduleName, memberPrefix, replace, execFilter, cfg,
		)
	}
	searchScope := doc.findScopeAtPosition(pos)
	if searchScope == nil {
		searchScope = root
	}
	if searchScope == nil {
		return nil
	}
	if writes {
		return writeTargetCompletions(ctx, searchScope, prefix)
	}
	items := scopeCompletions(ctx, doc, searchScope, prefix, execFilter, cfg)
	return appendModuleMemberCompletions(
		items, doc, searchScope, prefix, replace, execFilter, cfg,
	)
}

func detectCursorNesting(
	doc *document,
	pos protocol.Position,
	cfg parser.Config,
) nestingKind {
	tokens := tokenizeContent(doc.Content, cfg)
	nesting := detectNesting(getTokensBeforeCursor(tokens, pos))
	if doc.isBlock() && nesting == nestingTopLevel {
		return nestingFunction
	}
	return nesting
}

func allowedCategories(
	completionCtx CompletionContext,
	nesting nestingKind,
) completionCategory {
	allowed := getAllowedCategories(completionCtx)
	statementStart := completionCtx == ContextStatementStart ||
		completionCtx == ContextUnknown
	switch nesting {
	case nestingSequenceBody:
		// A sequence body accepts `stage` / nested `sequence` declarations
		// plus flow statements and single invocations (per the grammar's
		// `bodyItem`). That allows channel references, flow / exec-both
		// functions, constants, and module-qualified members alongside the
		// stage keyword.
		return categorySequenceKeyword | categoryValue | categoryFunction
	case nestingTopLevel:
		if statementStart {
			allowed |= categoryTopLevelKeyword
		}
	case nestingFunction:
		if statementStart {
			allowed |= categoryFunctionKeyword
		}
	case nestingStageBody:
		if statementStart {
			allowed |= categoryStageKeyword
		}
	default:
		panic(fmt.Sprintf("unknown nesting kind %d", nesting))
	}
	return allowed
}

func keywordCompletions(
	allowed completionCategory,
	prefix string,
) []protocol.CompletionItem {
	items := make([]protocol.CompletionItem, 0, len(completions))
	for _, c := range completions {
		if (c.Category&allowed) == 0 || !strings.HasPrefix(c.Label, prefix) {
			continue
		}
		item := protocol.CompletionItem{
			Label:  c.Label,
			Kind:   c.Kind,
			Detail: optStr(c.Detail),
		}
		if c.Doc != "" {
			item.Documentation = protocol.String(c.Doc)
		}
		if c.Insert != "" {
			item.InsertText = protocol.NewOptional(c.Insert)
			item.InsertTextFormat = c.InsertFormat
		}
		items = append(items, item)
	}
	return items
}

func qualifiedCompletions(
	ctx context.Context,
	doc *document,
	root *symbol.Symbol,
	moduleName, memberPrefix string,
	replace protocol.Range,
	execFilter symbol.ExecContext,
	cfg parser.Config,
) []protocol.CompletionItem {
	mod, imported := resolveCompletionModule(ctx, doc, root, moduleName, replace.End)
	if mod == nil || mod.Kind != symbol.KindModule {
		return nil
	}
	var (
		name       = moduleName
		importEdit []protocol.TextEdit
	)
	if !imported {
		name, importEdit = importBinding(doc, mod.Name, cfg)
	}
	var items []protocol.CompletionItem
	for _, sym := range mod.Children() {
		if sym.Internal || (mod.UserDefined && !sym.Exported) ||
			(sym.Kind != symbol.KindFunction && sym.Kind != symbol.KindConstant) {
			continue
		}
		if !sym.Exec.Compatible(execFilter) ||
			!strings.HasPrefix(sym.Name, memberPrefix) {
			continue
		}
		item := qualifiedMemberItem(sym, name+"."+sym.Name, replace)
		item.FilterText = protocol.NewOptional(moduleName + "." + sym.Name)
		item.AdditionalTextEdits = importEdit
		items = append(items, item)
	}
	return items
}

// withoutDotBefore returns content with the dot that ends at pos removed.
func withoutDotBefore(content string, pos protocol.Position) (string, bool) {
	offset := 0
	for i, line := range strings.SplitAfter(content, "\n") {
		if uint32(i) != pos.Line {
			offset += len(line)
			continue
		}
		runes := []rune(line)
		col := len(string(runes[:min(int(pos.Character), len(runes))]))
		if col == 0 || line[col-1] != '.' {
			return "", false
		}
		return content[:offset+col-1] + content[offset+col:], true
	}
	return "", false
}

// copyMemberCompletions returns the members of the body that holder names, if any.
func copyMemberCompletions(
	ctx context.Context,
	doc *document,
	holder, prefix string,
	replace protocol.Range,
) ([]protocol.CompletionItem, bool) {
	scope := doc.findScopeAtPosition(replace.End)
	head, tail, _ := strings.Cut(holder, ".")
	name := parser.Name{Head: head, Tail: tail}
	variable, path, err := scope.CopyVariable(ctx, name, symbol.WithoutUsageTracking)
	if err != nil || variable == nil {
		return nil, false
	}
	body := variable.Target
	if path != "" {
		if body = copyMember(ctx, scope, name); body == nil {
			return nil, false
		}
	}
	// No line can name a member inside a stage.
	if stage, _ := variable.Target.StageHolder(path); stage != nil ||
		body.Kind == symbol.KindStage {
		return nil, true
	}
	var items []protocol.CompletionItem
	for _, member := range body.BodyMembers() {
		if strings.HasPrefix(member.Name, prefix) {
			items = append(
				items,
				qualifiedMemberItem(member, holder+"."+member.Name, replace),
			)
		}
	}
	return items, true
}

func resolveCompletionModule(
	ctx context.Context,
	doc *document,
	root *symbol.Symbol,
	moduleName string,
	pos protocol.Position,
) (mod *symbol.Symbol, imported bool) {
	// The STL prelude in root keeps completion working before the document is
	// analyzed. An alias means the module is already imported.
	for _, scope := range []*symbol.Symbol{doc.findScopeAtPosition(pos), root} {
		if scope == nil || mod != nil {
			continue
		}
		if m, err := scope.Resolve(
			ctx,
			moduleName,
			symbol.IncludeInternal,
			symbol.WithoutUsageTracking,
		); err == nil {
			mod = m
		}
	}
	if mod != nil && mod.Kind == symbol.KindModuleAlias && mod.Target != nil {
		return mod.Target, true
	}
	return mod, false
}

func scopeCompletions(
	ctx context.Context,
	doc *document,
	scope *symbol.Symbol,
	prefix string,
	execFilter symbol.ExecContext,
	cfg parser.Config,
) []protocol.CompletionItem {
	symbols, err := scope.Search(ctx, prefix)
	if err != nil {
		return nil
	}
	var items []protocol.CompletionItem
	for _, sym := range symbols {
		if sym.Kind == symbol.KindFunction && !sym.Exec.Compatible(execFilter) {
			continue
		}
		item := symbolCompletionItem(sym)
		if sym.Kind == symbol.KindChannel {
			insertChannelText(&item, scope)
		}
		if sym.Kind == symbol.KindModule {
			name, importEdit := importBinding(doc, sym.Name, cfg)
			if name != sym.Name {
				continue
			}
			item.AdditionalTextEdits = importEdit
		}
		applyInvocationSuffix(&item, sym)
		items = append(items, item)
	}
	return items
}

// writeTargetCompletions returns the names at scope that a write in a func body can
// take as its target: a channel, a name that holds one, and a struct with a channel
// field.
func writeTargetCompletions(
	ctx context.Context,
	scope *symbol.Symbol,
	prefix string,
) []protocol.CompletionItem {
	symbols, err := scope.Search(ctx, prefix)
	if err != nil {
		return nil
	}
	var items []protocol.CompletionItem
	for _, sym := range symbols {
		if !holdsWritable(sym) {
			continue
		}
		item := symbolCompletionItem(sym)
		if sym.Kind == symbol.KindChannel {
			insertChannelText(&item, scope)
		}
		items = append(items, item)
	}
	return items
}

// holdsWritable reports whether sym is or holds a channel that a program can write, or
// a struct with a field that does.
func holdsWritable(sym *symbol.Symbol) bool {
	if sym.HoldsStruct() {
		return slices.ContainsFunc(sym.Struct.Type.Inputs, func(p types.Param) bool {
			return isWritable(p.Type)
		})
	}
	// A variable with a channel type and no source holds an expression.
	return isWritable(sym.Type) &&
		(sym.Kind != symbol.KindVariable || sym.SourceID != nil)
}

func isWritable(t types.Type) bool {
	return t.Kind == types.KindChan &&
		types.ChanDirectionWrite.CheckCompatibility(t.ChanDirection) == nil
}

// insertChannelText makes item, whose label is the path of a channel, insert the text
// that names the channel at scope.
func insertChannelText(item *protocol.CompletionItem, scope *symbol.Symbol) {
	if text := scope.ChannelText(item.Label); text != item.Label {
		item.InsertText = protocol.NewOptional(text)
	}
}

func qualifiedMemberItem(
	member *symbol.Symbol,
	qualifiedName string,
	replace protocol.Range,
) protocol.CompletionItem {
	item := symbolCompletionItem(member)
	item.FilterText = protocol.NewOptional(qualifiedName)
	item.TextEdit = &protocol.TextEdit{Range: replace, NewText: qualifiedName}
	applyInvocationSuffix(&item, member)
	return item
}

func getAllowedCategories(ctx CompletionContext) completionCategory {
	switch ctx {
	case contextWriteTarget:
		return 0
	case ContextTypeAnnotation:
		return categoryType
	case ContextExpression:
		return categoryValue | categoryFunction | categoryUnit
	case ContextStatementStart:
		return categoryValue | categoryFunction
	case ContextUnknown, ContextComment, ContextInputParamName, ContextInputParamValue,
		contextAuthorityEntry, contextImportPath, ContextNone:
	default:
		panic(fmt.Sprintf("unknown completion context %d", ctx))
	}
	return categoryFunction | categoryUnit | categoryValue
}

func symbolCompletionItem(sym *symbol.Symbol) protocol.CompletionItem {
	// Modules are namespace containers, not values, so they have no
	// types.Type. Rendering them via Type.String() would surface the
	// "invalid" fallback as the completion's detail, which is wrong for
	// the user. The Module completion kind also gives the editor an
	// accurate icon. The auto-import edit for a bare KindModule is
	// attached by the caller via importBinding, which needs the
	// document context this function does not have.
	if sym.Kind == symbol.KindModule || sym.Kind == symbol.KindModuleAlias {
		return protocol.CompletionItem{
			Label:  sym.Name,
			Kind:   protocol.CompletionItemKindModule,
			Detail: protocol.NewOptional("module"),
		}
	}
	detail := sym.Type.String()
	kind := protocol.CompletionItemKindVariable
	if strings.Contains(detail, "->") {
		kind = protocol.CompletionItemKindFunction
	}
	if sym.Kind == symbol.KindConstant {
		kind = protocol.CompletionItemKindConstant
	}
	return protocol.CompletionItem{
		Label:  sym.Name,
		Kind:   kind,
		Detail: optStr(detail),
	}
}

// getImportPathCompletions returns the modules in doc's scope chain and the user
// module paths that start with prefix. Used in the module-name slot of an `import`.
func (s *Server) getImportPathCompletions(
	ctx context.Context,
	doc *document,
	prefix string,
	pos protocol.Position,
	root *symbol.Symbol,
) []protocol.CompletionItem {
	scope := doc.findScopeAtPosition(pos)
	if scope == nil {
		scope = root
	}
	if scope == nil {
		return []protocol.CompletionItem{}
	}
	var items []protocol.CompletionItem
	seen := make(set.Set[string])
	for sc := scope; sc != nil; sc = sc.Parent {
		for _, child := range sc.Children() {
			if child.Kind != symbol.KindModule || child.Internal {
				continue
			}
			if !strings.HasPrefix(child.Name, prefix) {
				continue
			}
			if seen.Contains(child.Name) {
				continue
			}
			seen.Add(child.Name)
			items = append(items, protocol.CompletionItem{
				Label:  child.Name,
				Kind:   protocol.CompletionItemKindModule,
				Detail: protocol.NewOptional("module"),
			})
		}
	}
	if root == nil || root.ModuleResolver() == nil {
		return items
	}
	modules, err := root.ModuleResolver().Search(ctx, prefix)
	if err != nil {
		s.cfg.L.Error("failed to search modules", zap.Error(err))
		return items
	}
	// A path holds dots, which the client does not count as part of the word, so
	// each item replaces the whole typed prefix.
	start := protocol.Position{
		Line:      pos.Line,
		Character: pos.Character - uint32(len(prefix)),
	}
	for _, m := range modules {
		items = append(items, protocol.CompletionItem{
			Label:  m.Name,
			Kind:   protocol.CompletionItemKindModule,
			Detail: protocol.NewOptional("module"),
			TextEdit: &protocol.TextEdit{
				Range:   protocol.Range{Start: start, End: pos},
				NewText: m.Name,
			},
		})
	}
	return items
}

// sourceImportAlias returns the name that a top-level import of moduleName binds in
// the document text (loose or block form): the AS identifier, else the last path
// segment. It is the fallback for when the document has a parse error and the
// analyzer drops its symbol tree. The lexer succeeds even when the parser fails, so
// the scan stays accurate while the user types.
func sourceImportAlias(content, moduleName string, cfg parser.Config) (string, bool) {
	tokens := visibleTokens(tokenizeContent(content, cfg))
	for i := 0; i < len(tokens); i++ {
		if tokens[i].GetTokenType() != parser.ArcLexerIMPORT {
			continue
		}
		i++
		if i >= len(tokens) {
			break
		}
		if tokens[i].GetTokenType() != parser.ArcLexerLPAREN {
			if path, alias, _ := readImportItem(tokens, i); path == moduleName {
				return alias, true
			}
			continue
		}
		var (
			alias string
			found bool
		)
		if alias, found, i = importBlockAlias(tokens, i+1, moduleName); found {
			return alias, true
		}
	}
	return "", false
}

// importBlockAlias scans the entries of an import block from tokens[i] and returns
// the name bound by the entry that imports moduleName, whether one does, and the
// index where the scan stopped.
func importBlockAlias(
	tokens []antlr.Token,
	i int,
	moduleName string,
) (string, bool, int) {
	for i < len(tokens) && tokens[i].GetTokenType() != parser.ArcLexerRPAREN {
		path, alias, next := readImportItem(tokens, i)
		if next == i {
			i++
			continue
		}
		if path == moduleName {
			return alias, true, i
		}
		i = next
	}
	return "", false, i
}

// readImportItem reads tokens at start as an importItem (importPath (AS IDENTIFIER)?)
// and returns its path, the name it binds, and the index of the first token past the
// item. Returns ("", "", start) when tokens[start] is not a valid importPath head.
func readImportItem(tokens []antlr.Token, start int) (string, string, int) {
	path, i := readImportPath(tokens, start)
	if i == start {
		return "", "", start
	}
	alias := path
	if _, last, ok := strings.CutLast(path, "."); ok {
		alias = last
	}
	if i < len(tokens) && tokens[i].GetTokenType() == parser.ArcLexerAS {
		i++
		if i < len(tokens) && tokens[i].GetTokenType() == parser.ArcLexerIDENTIFIER {
			alias = tokens[i].GetText()
			i++
		}
	}
	return path, alias, i
}

// readImportPath reads tokens at start as an importPath
// (importPathHead (DOT IDENTIFIER)*) and returns its dotted text along with
// the index of the first token past the path. Returns ("", start) when
// tokens[start] is not a valid importPath head.
func readImportPath(tokens []antlr.Token, start int) (string, int) {
	if start >= len(tokens) {
		return "", start
	}
	head := tokens[start].GetTokenType()
	if head != parser.ArcLexerIDENTIFIER && head != parser.ArcLexerAUTHORITY {
		return "", start
	}
	var b strings.Builder
	b.WriteString(tokens[start].GetText())
	i := start + 1
	for i+1 < len(tokens) &&
		tokens[i].GetTokenType() == parser.ArcLexerDOT &&
		tokens[i+1].GetTokenType() == parser.ArcLexerIDENTIFIER {
		b.WriteByte('.')
		b.WriteString(tokens[i+1].GetText())
		i += 2
	}
	return b.String(), i
}

// applyInvocationSuffix appends a `($0)` snippet to the completion item of a symbol
// that takes arguments so the cursor lands inside the parens. No-op for other symbols,
// which insert their bare name. The suffix is appended to TextEdit.NewText when set,
// otherwise to InsertText (falling back to Label when InsertText is empty).
func applyInvocationSuffix(item *protocol.CompletionItem, sym *symbol.Symbol) {
	if sym.Kind != symbol.KindFunction && !sym.IsTemplate() {
		return
	}
	suffix := "($0)"
	if edit, ok := item.TextEdit.(*protocol.TextEdit); ok {
		edit.NewText += suffix
	} else {
		base, _ := item.InsertText.Get()
		if base == "" {
			base = item.Label
		}
		item.InsertText = protocol.NewOptional(base + suffix)
	}
	item.InsertTextFormat = protocol.InsertTextFormatSnippet
}

// importBinding returns the name that the document text binds to moduleName, and the
// edits that import moduleName when the text does not import it. The symbol tree has
// no alias while the document has a parse error, so the name comes from the text.
func importBinding(
	doc *document,
	moduleName string,
	cfg parser.Config,
) (string, []protocol.TextEdit) {
	if alias, ok := sourceImportAlias(doc.Content, moduleName, cfg); ok {
		return alias, nil
	}
	return moduleName, formatter.AddImport(doc.IR.Symbols, moduleName)
}

// buildAutoImportEditFromSnapshot returns the edits that import moduleName into the
// document with content and the root scope symbols, or nil when it is imported.
func buildAutoImportEditFromSnapshot(
	content string,
	symbols *symbol.Symbol,
	moduleName string,
) []protocol.TextEdit {
	// The analyzer's symbol tree is dropped whenever the document has a
	// parse error — which happens routinely while the user is mid-typing
	// a `.` member access right after auto-importing. Without this
	// token-level fallback the dot completion would re-add the import
	// the user just inserted. A textual scan answers "is moduleName
	// already imported?" without needing a valid AST.
	if _, ok := sourceImportAlias(content, moduleName, parser.Config{}); ok {
		return nil
	}
	return formatter.AddImport(symbols, moduleName)
}

// appendModuleMemberCompletions adds completion items for module
// members reachable from scope (walking via Parent), surfaced under
// their qualified name when the user has typed a bare prefix. Each item
// replaces the typed bare prefix with `name.member`, where name is the
// import alias or the module name, and attaches an auto-import edit when
// the module is not already in scope. Each module is emitted once across
// the scope chain, so a module that appears both as a file-root alias and
// as an ambient KindModule comes only from the alias, which is
// encountered first.
func appendModuleMemberCompletions(
	items []protocol.CompletionItem,
	doc *document,
	scope *symbol.Symbol,
	prefix string,
	replace protocol.Range,
	execFilter symbol.ExecContext,
	cfg parser.Config,
) []protocol.CompletionItem {
	seen := make(set.Set[*symbol.Symbol])
	for s := scope; s != nil; s = s.Parent {
		for _, child := range s.Children() {
			mod, imported, ok := completionModule(child)
			if !ok || seen.Contains(mod) {
				continue
			}
			seen.Add(mod)
			var (
				name       = child.Name
				importEdit []protocol.TextEdit
				resolved   = imported
			)
			for _, member := range mod.Children() {
				if !isMemberCompletion(mod, member, prefix, execFilter) {
					continue
				}
				if !resolved {
					name, importEdit = importBinding(doc, mod.Name, cfg)
					resolved = true
				}
				qualifiedName := name + "." + member.Name
				item := qualifiedMemberItem(member, qualifiedName, replace)
				item.Label = qualifiedName
				item.AdditionalTextEdits = importEdit
				items = append(items, item)
			}
		}
	}
	return items
}

// completionModule returns the module that child names, and whether child is an
// import alias of it.
func completionModule(child *symbol.Symbol) (*symbol.Symbol, bool, bool) {
	switch {
	case child.Kind == symbol.KindModule && !child.Internal:
		return child, false, true
	case child.Kind == symbol.KindModuleAlias && child.Target != nil &&
		!child.Target.Internal:
		return child.Target, true, true
	default:
		return nil, false, false
	}
}

func isMemberCompletion(
	mod, member *symbol.Symbol,
	prefix string,
	execFilter symbol.ExecContext,
) bool {
	if member.Internal || member.Name == "" || (mod.UserDefined && !member.Exported) {
		return false
	}
	if member.Kind == symbol.KindFunction && !member.Exec.Compatible(execFilter) {
		return false
	}
	return strings.HasPrefix(member.Name, prefix)
}

func (s *Server) getAuthorityEntryCompletions(
	ctx context.Context,
	doc *document,
	prefix string,
	pos protocol.Position,
	root *symbol.Symbol,
) []protocol.CompletionItem {
	existing := extractAuthorityExistingChannels(
		doc.Content,
		pos,
		parser.Config{},
	)
	existingSet := set.New(existing...)
	var items []protocol.CompletionItem
	appendChanCompletions := func(scope, sym *symbol.Symbol) {
		if existingSet.Contains(sym.Name) {
			return
		}
		if item, ok := s.authorityItem(ctx, scope, sym); ok {
			existingSet.Add(sym.Name)
			items = append(items, item)
		}
	}
	if root != nil {
		symbols, err := root.Search(ctx, prefix)
		if err != nil {
			s.cfg.L.Error(
				"failed to search global resolver for authority completions",
				zap.Error(err),
			)
		}
		for _, sym := range symbols {
			appendChanCompletions(root, sym)
		}
	}
	if doc.IR.Symbols != nil {
		scopes, err := doc.IR.Symbols.Search(ctx, prefix)
		if err != nil {
			s.cfg.L.Error(
				"failed to search scope for authority completions",
				zap.Error(err),
			)
		}
		for _, scope := range scopes {
			appendChanCompletions(doc.IR.Symbols, scope)
		}
	}
	return items
}

// authorityItem returns the completion of an authority entry for sym, found by a search
// of scope. It returns false when sym names no channel.
func (s *Server) authorityItem(
	ctx context.Context,
	scope, sym *symbol.Symbol,
) (protocol.CompletionItem, bool) {
	_, ok, err := sym.ChannelKey(ctx)
	if err != nil {
		s.cfg.L.Error(
			"failed to find the channel of an authority completion",
			zap.Error(err),
		)
	}
	if !ok {
		return protocol.CompletionItem{}, false
	}
	item := protocol.CompletionItem{
		Label:  sym.Name,
		Kind:   protocol.CompletionItemKindVariable,
		Detail: protocol.NewOptional(sym.Type.String()),
	}
	if sym.Kind == symbol.KindChannel {
		insertChannelText(&item, scope)
	}
	return item, true
}

func (s *Server) resolveFunctionType(
	ctx context.Context,
	doc *document,
	name string,
	root *symbol.Symbol,
) (types.Type, bool) {
	for _, scope := range []*symbol.Symbol{doc.IR.Symbols, root} {
		if scope == nil {
			continue
		}
		sym, err := scope.ResolveCallee(ctx, name, "", symbol.WithoutUsageTracking)
		if err == nil &&
			(sym.Type.Kind == types.KindFunction || sym.IsTemplate()) {
			return sym.Type, true
		}
	}
	return types.Type{}, false
}

func (s *Server) collectSymbols(
	ctx context.Context,
	doc *document,
	prefix string,
	filter func(types.Type) bool,
	root *symbol.Symbol,
) []protocol.CompletionItem {
	seen := make(set.Set[string])
	var items []protocol.CompletionItem
	addItem := func(scope, sym *symbol.Symbol) {
		if seen.Contains(sym.Name) || !filter(sym.Type) {
			return
		}
		seen.Add(sym.Name)
		item := protocol.CompletionItem{
			Label:  sym.Name,
			Kind:   protocol.CompletionItemKindVariable,
			Detail: protocol.NewOptional(sym.Type.String()),
		}
		if sym.Kind == symbol.KindChannel {
			insertChannelText(&item, scope)
		}
		items = append(items, item)
	}
	if root != nil {
		symbols, err := root.Search(ctx, prefix)
		if err == nil {
			for _, sym := range symbols {
				addItem(root, sym)
			}
		}
	}
	if doc.IR.Symbols != nil {
		scopes, err := doc.IR.Symbols.Search(ctx, prefix)
		if err == nil {
			for _, scope := range scopes {
				addItem(doc.IR.Symbols, scope)
			}
		}
	}
	return items
}

func (s *Server) getInputParamCompletions(
	ctx context.Context,
	doc *document,
	prefix string,
	inputInfo *inputContextInfo,
	root *symbol.Symbol,
) []protocol.CompletionItem {
	fnType, ok := s.resolveFunctionType(ctx, doc, inputInfo.functionName, root)
	if !ok {
		return []protocol.CompletionItem{}
	}
	existingSet := set.New(inputInfo.existingParams...)
	var items []protocol.CompletionItem
	for _, param := range fnType.Inputs {
		if existingSet.Contains(param.Name) || !strings.HasPrefix(param.Name, prefix) {
			continue
		}
		items = append(items, protocol.CompletionItem{
			Label:            param.Name,
			Kind:             protocol.CompletionItemKindProperty,
			Detail:           protocol.NewOptional(param.Type.String()),
			InsertText:       protocol.NewOptional(param.Name + "="),
			InsertTextFormat: protocol.InsertTextFormatPlainText,
		})
	}
	return items
}

func (s *Server) getInputValueCompletions(
	ctx context.Context,
	doc *document,
	prefix string,
	inputInfo *inputContextInfo,
	root *symbol.Symbol,
) []protocol.CompletionItem {
	fnType, ok := s.resolveFunctionType(ctx, doc, inputInfo.functionName, root)
	if !ok {
		return []protocol.CompletionItem{}
	}
	param, found := fnType.Inputs.Get(inputInfo.currentParamName)
	if !found {
		return []protocol.CompletionItem{}
	}
	var items []protocol.CompletionItem
	if param.Type.Kind == types.KindChan {
		items = s.collectSymbols(ctx, doc, prefix, func(t types.Type) bool {
			return t.Kind == types.KindChan
		}, root)
	} else if param.Type.IsNumeric() {
		for _, c := range completions {
			if (c.Category&categoryUnit) == 0 || !strings.HasPrefix(c.Label, prefix) {
				continue
			}
			items = append(items, protocol.CompletionItem{
				Label:  c.Label,
				Kind:   c.Kind,
				Detail: optStr(c.Detail),
			})
		}
	}
	nonChanSymbols := s.collectSymbols(ctx, doc, prefix, func(t types.Type) bool {
		return t.Kind != types.KindChan
	}, root)
	items = append(items, nonChanSymbols...)
	return items
}
