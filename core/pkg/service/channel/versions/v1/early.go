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
	"github.com/synnaxlabs/x/set"
)

// PathNames returns how text reads each channel name when a bare name reads only a
// channel that is in no folder: each channel in a folder by its path in paths, and each
// other channel by its name in channels.
func PathNames(channels map[Key]TextChannel, paths map[Key]string) *Renames {
	r := &Renames{
		bound:    make(map[string]binding, len(channels)),
		channels: channels,
	}
	for key, c := range channels {
		name, folded := paths[key]
		if !folded {
			name = c.Name
		}
		r.bound[name] = binding{key: key}
	}
	return r
}

// EarlyUses rewrites text that uses the name of a channel above a declaration of that
// name, which Arc refuses (codes.UseBeforeDeclaration). An older Core compiled such
// text, and only an alias outside a function, such as `y := pt`, then read the channel.
type EarlyUses struct {
	// Names is how the text reads each channel name (PathNames).
	Names *Renames
	// Ambient holds the global symbols beside the channels.
	Ambient []*symbol.Symbol
	// Kept holds the channels in folders that the texts still use by a bare name
	// (Rewriter.Held). A rewrite leaves each use of such a name, which would read
	// another channel in quotes.
	Kept []Key
}

var _ TextRewriter = EarlyUses{}

// RewriteAll implements TextRewriter.
func (e EarlyUses) RewriteAll(ctx context.Context, srcs []Source) ([]Result, error) {
	results := make([]Result, len(srcs))
	for i, src := range srcs {
		var err error
		if results[i], err = e.Rewrite(ctx, src); err != nil {
			return nil, err
		}
	}
	return results, nil
}

// Rewrite puts the channel name of each such alias in quotes, so the alias reads the
// same channel. The References of the result are each early use of a name that Kept
// does
// not hold, in order, and each that is not an alias is kept (Reference.Kept).
func (e EarlyUses) Rewrite(ctx context.Context, src Source) (Result, error) {
	res := Result{Text: src.Text}
	w := Rewriter{Renames: e.Names, Ambient: e.Ambient}
	base, parsed, err := w.parse(ctx, src, src.Text, names{renames: e.Names})
	if err != nil || !parsed {
		return res, err
	}
	res.Parsed = true
	base.analyze()
	// A sequence that a variable declares has a template and a copy of each symbol,
	// which
	// share the declaration in the text.
	declared := make(set.Set[antlr.ParserRuleContext])
	for _, sym := range base.scope.UsedAsChannel() {
		declared.Add(sym.AST)
	}
	if len(declared) == 0 {
		return res, nil
	}
	kept := make(set.Set[string], len(e.Kept))
	for _, key := range e.Kept {
		kept.Add(e.Names.channels[key].Name)
	}
	var (
		text    strings.Builder
		written int
		findErr error
	)
	identifiers(src.Text, w.Config, func(id identifier) {
		if id.quoted || id.member || kept.Contains(id.name) || findErr != nil {
			return
		}
		r := Reference{Name: id.name, NewName: id.name}
		r.Line, r.Column = position(src.Text, id.start)
		column := base.column(r)
		at := symbol.ScopeAt(base.scope, r.Line, column)
		sym, err := lookup(ctx, at, id.name)
		if err != nil {
			findErr = err
			return
		}
		if sym == nil || !declared.Contains(sym.AST) ||
			!isEarly(at, sym, r.Line, column) {
			return
		}
		r.Binding, r.Bound = symbol.KindChannel, true
		if aliased(base.scope, r.Line, column) {
			text.WriteString(src.Text[written:id.start])
			text.WriteString(parser.QuotePath(id.name))
			written = id.end
		} else {
			r.Captured, r.Kept = true, true
		}
		res.References = append(res.References, r)
	})
	if findErr != nil {
		return Result{}, findErr
	}
	text.WriteString(src.Text[written:])
	res.Text = text.String()
	return res, nil
}

// isEarly reports whether a use of the name of sym at line and column, whose deepest
// scope is at, comes before the declaration of sym ends. The name in the declaration
// itself is not a use.
func isEarly(at, sym *symbol.Symbol, line, column int) bool {
	start := sym.AST.GetStart()
	if line != start.GetLine() {
		return line < start.GetLine() || at == sym
	}
	return column < start.GetColumn() || column > start.GetColumn() && at == sym
}
