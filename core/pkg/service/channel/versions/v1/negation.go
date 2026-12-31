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

	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
)

// Negations rewrites text of a v0.62 Core, which accepted '-' on a value of an unsigned
// type and wrapped the result. It writes `-x` as `(0 - x)`, which wraps to the same
// value. A literal that takes the unit of its target, as in `y u16 s := -5000ms`, gets
// a cast to that type, since the subtraction would convert after it wraps. It runs
// after the dash pass.
type Negations struct {
	// Renames binds each name of the text to one channel.
	Renames *Renames
	// Ambient holds the global symbols beside the channels.
	Ambient []*symbol.Symbol
	// Modules returns a new resolver of the modules that one text imports. May be nil.
	Modules func() symbol.ModuleResolver
}

// ModuleSource returns the text of the module at an import path, or an error when the
// path holds none.
type ModuleSource = func(ctx context.Context, path string) (string, error)

// NewStoredNegations returns Negations for the texts that a v0.62 Core stored, whose
// modules source reads. It rewrites the text of each module before it reads its
// members, since the analysis refuses a '-' that Negations rewrites.
func NewStoredNegations(
	renames *Renames,
	ambient []*symbol.Symbol,
	source ModuleSource,
) Negations {
	n, rewritten := Negations{Renames: renames, Ambient: ambient}, map[string]string{}
	load := func(ctx context.Context, path string) (text.Module, error) {
		if _, ok := rewritten[path]; !ok {
			raw, err := source(ctx, path)
			if err != nil {
				return text.Module{}, err
			}
			// A cycle of imports reads the stored text, and does not compile.
			rewritten[path] = raw
			res, err := n.rewrite(ctx, Source{Text: raw, Form: FormModule})
			if err != nil {
				return text.Module{}, err
			}
			rewritten[path] = res.Text
		}
		return text.Module{
			Text:     text.Text{Raw: rewritten[path]},
			Channels: names{renames: renames},
		}, nil
	}
	n.Modules = func() symbol.ModuleResolver {
		return text.NewLoader(text.LoaderConfig{
			Source:  load,
			Ambient: func() []*symbol.Symbol { return ambient },
			Config:  Rewriter{}.stored(),
		})
	}
	return n
}

var _ TextRewriter = Negations{}

// RewriteAll implements TextRewriter. A text that does not parse stays as it is.
func (n Negations) RewriteAll(ctx context.Context, srcs []Source) ([]Result, error) {
	results := make([]Result, len(srcs))
	for i, src := range srcs {
		var err error
		if results[i], err = n.rewrite(ctx, src); err != nil {
			return nil, err
		}
	}
	return results, nil
}

func (n Negations) rewrite(ctx context.Context, src Source) (Result, error) {
	w := Rewriter{Ambient: n.Ambient}
	if n.Modules != nil {
		w.Modules = n.Modules()
	}
	a, ok, err := w.Analyze(ctx, src, names{renames: n.Renames})
	if err != nil || !ok {
		return Result{Text: src.Text}, err
	}
	var (
		edits []text.Edit
		lines = lineOffsets(src.Text)
	)
	for _, negation := range a.Negations {
		// A v0.62 Core could not compile the negation of a series.
		if negation.Type.UnwrapChan().Kind == types.KindSeries {
			continue
		}
		// A token of a placeholder has its position in the source, but not its offset.
		at := func(line, column int) int {
			if line == 1 {
				column -= a.Shift
			}
			return lines[line-1] + column
		}
		minus := negation.AST.MINUS().GetSymbol()
		start := at(minus.GetLine(), minus.GetColumn())
		last := negation.AST.GetStop()
		end := at(last.GetLine(), last.GetColumn()) +
			last.GetStop() - last.GetStart() + 1
		open, closing := "(0 - ", ")"
		if negation.Target.IsValid() {
			open, closing = open+negation.Target.String()+"(", "))"
		}
		edits = append(edits,
			text.Edit{Start: start, End: start + 1, Text: open},
			text.Edit{Start: end, End: end, Text: closing},
		)
	}
	return Result{Text: text.Rewrite(src.Text, edits), Parsed: true}, nil
}

// lineOffsets returns the offset in characters of the start of each line of src.
func lineOffsets(src string) []int {
	offsets, at := []int{0}, 0
	for _, r := range src {
		at++
		if r == '\n' {
			offsets = append(offsets, at)
		}
	}
	return offsets
}
