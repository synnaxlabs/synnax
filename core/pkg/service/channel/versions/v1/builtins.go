// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"context"
	"strings"

	"github.com/antlr4-go/antlr/v4"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/set"
)

// BuiltinNames returns the names of the built-in functions that a declaration in v0.62
// text could hide, and that Arc now refuses for one.
func BuiltinNames() []string { return []string{"len", "select"} }

// builtinNameKey returns the key of the new name that the upgrade gave each declaration
// named name in the Arcs of the Core.
func builtinNameKey(name string) []byte { return []byte("sy_v63_builtin_name_" + name) }

// Builtins rewrites text that declares a name of BuiltinNames: the declaration and each
// use of it get one new name. A call of the built-in function, a use of a channel, and
// an exported declaration of a module keep the name. It runs after Dashes.
type Builtins struct {
	rewriter Rewriter
	// names holds the new name of each of BuiltinNames, and shared the one in a call of
	// a member of a module. They differ only in a file that holds another shared.
	names, shared map[string]string
}

var _ TextRewriter = Builtins{}

// NewBuiltins returns the rewriter of srcs, every text that can import another of them.
// renames is from DashRename, and ambient holds the global symbols beside the channels.
// The new name of len is len_1, or the next of len_2 and so on that no text or channel
// holds. All of srcs share it, so an input and the calls that name it agree.
func NewBuiltins(renames *Renames, ambient []*symbol.Symbol, srcs []Source) Builtins {
	names, used := make(map[string]string), namesIn(renames, srcs)
	for _, name := range BuiltinNames() {
		names[name] = freeName(name, used)
	}
	return Builtins{
		rewriter: Rewriter{Renames: renames, Ambient: ambient},
		names:    names,
		shared:   names,
	}
}

// NewFileBuiltins returns the rewriter of srcs, the texts of one Arc file, with the new
// names in the Arcs of the Core (Store), so that the file agrees with a module of the
// Core. Where a text or a channel holds such a name, the own names of the file get
// another one.
func NewFileBuiltins(
	renames *Renames,
	ambient []*symbol.Symbol,
	srcs []Source,
	r kv.Reader,
) (Builtins, error) {
	names, shared := make(map[string]string), make(map[string]string)
	used := namesIn(renames, srcs)
	for _, name := range BuiltinNames() {
		stored, err := storedName(r, builtinNameKey(name), firstName(name))
		if err != nil {
			return Builtins{}, err
		}
		names[name], shared[name] = stored, stored
		if used.Contains(stored) {
			names[name] = freeName(name, used)
		}
	}
	return Builtins{
		rewriter: Rewriter{Renames: renames, Ambient: ambient},
		names:    names,
		shared:   shared,
	}, nil
}

// Store records the new names of b for NewFileBuiltins.
func (b Builtins) Store(ctx context.Context, w kv.Writer) error {
	for name, renamed := range b.shared {
		if err := w.Set(ctx, builtinNameKey(name), []byte(renamed)); err != nil {
			return err
		}
	}
	return nil
}

// Name returns the new name of a declaration named name, one of BuiltinNames.
func (b Builtins) Name(name string) string { return b.names[name] }

// RewriteAll implements TextRewriter.
func (b Builtins) RewriteAll(ctx context.Context, srcs []Source) ([]Result, error) {
	results := make([]Result, len(srcs))
	for i, src := range srcs {
		var err error
		if results[i], err = b.rewrite(ctx, src); err != nil {
			return nil, err
		}
	}
	return results, nil
}

// rewrite rewrites the text of src. It keeps a text that does not parse.
func (b Builtins) rewrite(ctx context.Context, src Source) (Result, error) {
	res := Result{Text: src.Text, Parsed: true}
	var found []identifier
	identifiers(src.Text, b.rewriter.Config, func(id identifier) {
		if _, ok := b.names[id.name]; ok && !id.quoted {
			found = append(found, id)
		}
	})
	if len(found) == 0 {
		return res, nil
	}
	base, parsed, err := b.rewriter.parse(ctx, src, src.Text, resolverOf(b.rewriter))
	if err != nil {
		return Result{}, err
	}
	if !parsed {
		return Result{Text: src.Text}, nil
	}
	base.analyze()
	var (
		out     strings.Builder
		last    = 0
		imports = b.imports(src.Text, base.ctx.AST)
	)
	for _, id := range found {
		name, ok := imports.paths[id.start]
		if !ok && !id.qualified {
			if name, ok, err = b.nameOf(ctx, src.Text, base, imports, id); err != nil {
				return Result{}, err
			}
		}
		if !ok {
			continue
		}
		out.WriteString(src.Text[last:id.start])
		out.WriteString(name)
		last = id.end
	}
	out.WriteString(src.Text[last:])
	res.Text = out.String()
	return res, nil
}

// nameOf returns the new name of id, which is no member and in no import path, in text,
// which base holds analyzed. It returns false when id keeps its name.
func (b Builtins) nameOf(
	ctx context.Context,
	text string,
	base parsed,
	imports importedNames,
	id identifier,
) (string, bool, error) {
	// No built-in function has an input or an output with one of these names.
	if id.label == labelLocal {
		return b.names[id.name], true, nil
	}
	if id.label == labelMember {
		return b.shared[id.name], true, nil
	}
	if imports.bound.Contains(id.name) {
		return b.names[id.name], !id.callee, nil
	}
	line, column := position(text, id.start)
	ref := Reference{Line: line, Column: column}
	at := symbol.ScopeAt(base.scope, line, base.column(ref))
	sym, err := lookup(ctx, at, id.name)
	if err != nil {
		return "", false, err
	}
	if sym == nil || isChannel(sym) || sym.Exported ||
		sym.Parent != nil && sym.Parent.Kind == symbol.KindAmbient {
		return "", false, nil
	}
	// The value of len := len(data) is a call of the function.
	return b.names[id.name], !id.callee || callable(sym), nil
}

// callable reports whether a text can call sym.
func callable(sym *symbol.Symbol) bool {
	return sym.Kind == symbol.KindFunction || sym.Kind == symbol.KindSequence ||
		sym.Kind == symbol.KindStage || sym.Type.Kind == types.KindFunction ||
		sym.Type.Kind == types.KindSequence || sym.Type.Kind == types.KindStage
}

// importedNames are the names of Builtins that the imports of a text use.
type importedNames struct {
	// paths holds the new text of a name in an import path, by its offset.
	paths map[int]string
	// bound holds each name that an import binds to a module.
	bound set.Set[string]
}

// imports returns the names that the imports of text use. ast is text, parsed. A module
// keeps its name, so an import of one gets the new name as its alias.
func (b Builtins) imports(text string, ast antlr.ParserRuleContext) importedNames {
	found := importedNames{paths: make(map[int]string), bound: make(set.Set[string])}
	program, ok := ast.(parser.IProgramContext)
	if !ok {
		return found
	}
	offset := byteOffsets(text)
	for _, imported := range parser.Imports(program) {
		path := imported.AST.ImportPath()
		segments := path.AllIDENTIFIER()
		if head := path.ImportPathHead().IDENTIFIER(); head != nil {
			segments = append([]antlr.TerminalNode{head}, segments...)
		}
		alias := imported.AST.IDENTIFIER()
		for i, segment := range segments {
			name := segment.GetText()
			renamed, ok := b.names[name]
			if !ok {
				continue
			}
			to := name
			if i == len(segments)-1 && alias == nil {
				found.bound.Add(name)
				to = name + " as " + renamed
			}
			found.paths[offset[segment.GetSymbol().GetStart()]] = to
		}
		if alias == nil {
			continue
		}
		if renamed, ok := b.names[alias.GetText()]; ok {
			found.bound.Add(alias.GetText())
			found.paths[offset[alias.GetSymbol().GetStart()]] = renamed
		}
	}
	return found
}
