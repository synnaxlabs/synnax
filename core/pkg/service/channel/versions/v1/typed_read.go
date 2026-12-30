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
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/x/diagnostics"
	"go.lsp.dev/protocol"
)

// TypedReads rewrites text of a v0.62 Core, which let a variable with a type follow a
// channel. It removes the type of each such variable, as the quick fix of the editor
// does. A function reads a channel one time, so its variables keep their types.
type TypedReads struct {
	// Renames binds each name of the text to one channel. The text can hold the old and
	// the new name of a renamed channel.
	Renames *Renames
	// Ambient holds the global symbols beside the channels.
	Ambient []*symbol.Symbol
	// Modules resolves the modules that the text imports. May be nil.
	Modules symbol.ModuleResolver
}

var _ TextRewriter = TypedReads{}

// RewriteAll implements TextRewriter. A text that does not parse, or that has another
// error, stays as it is, and its result has Parsed false. An assignment of a value that
// reads a channel to a variable also has no rewrite, since a flow gives other values.
// It
// stays, and its result has Parsed false, but the types of the text are removed.
func (t TypedReads) RewriteAll(ctx context.Context, srcs []Source) ([]Result, error) {
	w := Rewriter{Ambient: t.Ambient, Modules: t.Modules}
	results := make([]Result, len(srcs))
	for i, src := range srcs {
		results[i] = Result{Text: src.Text, Parsed: true}
		if src.Form != FormProgram && src.Form != FormModule {
			continue
		}
		a, ok, err := w.Analyze(ctx, src, t.Renames.Names())
		if err != nil {
			return nil, err
		}
		if !ok || slices.ContainsFunc(
			a.Diagnostics.Errors(),
			func(d diagnostics.Diagnostic) bool {
				return d.Code != codes.LiveValue.Code
			},
		) {
			results[i].Parsed = false
			continue
		}
		results[i].Parsed = !slices.ContainsFunc(
			a.Diagnostics.Errors(),
			func(d diagnostics.Diagnostic) bool { return len(d.Fixes) == 0 },
		)
		results[i].Text = text.Rewrite(src.Text, untypeEdits(src.Text, a))
	}
	return results, nil
}

// untypeEdits returns the edits of the fix of each live value that a reports in raw.
func untypeEdits(raw string, a Analysis) []text.Edit {
	lines := strings.SplitAfter(raw, "\n")
	// A position of a diagnostic counts runes, not UTF-16 units.
	offset := func(p protocol.Position) int {
		before := strings.Join(lines[:p.Line], "")
		return utf8.RuneCountInString(before) + int(p.Character)
	}
	var edits []text.Edit
	for _, d := range a.Diagnostics.Errors() {
		if len(d.Fixes) == 0 {
			continue
		}
		for _, e := range d.Fixes[0].Edits {
			edits = append(edits, text.Edit{
				Start: offset(e.Range.Start),
				End:   offset(e.Range.End),
				Text:  e.NewText,
			})
		}
	}
	return edits
}
