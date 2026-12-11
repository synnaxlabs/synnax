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

	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// PathRename returns how text that a Core stored while a bare name matched a channel in
// any folder reads each channel name. channels holds each channel by key, and paths the
// path of each channel in a folder. A name reads the channel with the highest key that
// holds it. The new name of that channel is its path when it is in a folder and cfg
// lexes each segment of the path as one identifier. A rewrite keeps only a captured
// reference on its name.
func PathRename(
	channels map[Key]TextChannel,
	paths map[Key]string,
	cfg parser.Config,
) *Renames {
	r := &Renames{
		bound:       make(map[string]binding, len(channels)),
		channels:    make(map[Key]TextChannel, len(channels)),
		after:       make(map[string]Key),
		paths:       paths,
		independent: true,
	}
	for key, c := range channels {
		if b, ok := r.bound[c.Name]; !ok || key > b.key {
			r.bound[c.Name] = binding{key: key}
		}
		r.channels[key] = c
	}
	for name, b := range r.bound {
		path, ok := paths[b.key]
		if !ok {
			continue
		}
		if _, unreadable := parser.UnreadableHint(path, cfg); unreadable {
			continue
		}
		r.bound[name] = binding{key: b.key, renamed: true}
		c := r.channels[b.key]
		c.Name = path
		r.channels[b.key] = c
		r.after[path] = b.key
	}
	return r
}

// Bound returns the key of the channel that name reads, and false when no channel held
// name.
func (r *Renames) Bound(name string) (Key, bool) {
	b, ok := r.bound[name]
	return b.key, ok
}

// Path returns the path of the channel with key, and false when the channel is not in a
// folder.
func (r *Renames) Path(key Key) (string, bool) {
	path, ok := r.paths[key]
	return path, ok
}

// unreadable returns the path of the channel in a folder that name reads, and false
// when the channel is not in a folder or the upgrade renamed it.
func (r *Renames) unreadable(name string) (string, bool) {
	b, ok := r.bound[name]
	if !ok || b.renamed {
		return "", false
	}
	return r.Path(b.key)
}

// Unreadable returns each reference of the text of src that reads, by a bare name, a
// channel in a folder that a PathRename did not rename, because Arc cannot read its
// path with w.Config. Each is kept, with the path as its new name. When the text does
// not parse or bind, it returns each bare identifier that holds such a name.
func (w Rewriter) Unreadable(ctx context.Context, src Source) ([]Reference, error) {
	// The analysis looks the new name up, so it holds the old name until the end.
	candidates, spans := w.find(src.Text, func(name string) (string, bool) {
		_, ok := w.Renames.unreadable(name)
		return name, ok
	})
	if len(candidates) == 0 {
		return nil, nil
	}
	base, parsed, err := w.parse(ctx, src, src.Text, names{renames: w.Renames})
	if err != nil {
		return nil, err
	}
	refs := candidates
	if parsed {
		base.analyze()
		reads, err := w.readsOf(ctx, src, candidates, spans)
		if err != nil {
			return nil, err
		}
		refs = nil
		for i, r := range candidates {
			if len(reads[i]) == 0 {
				continue
			}
			if r, err = bind(ctx, base, r, reads[i]); err != nil {
				return nil, err
			}
			if r.Bound && r.Binding == symbol.KindChannel {
				refs = append(refs, r)
			}
		}
	}
	for i, r := range refs {
		refs[i].NewName, _ = w.Renames.unreadable(r.Name)
		refs[i].Kept = true
	}
	return refs, nil
}

// Held returns each channel in a folder that the text of src, which res rewrote, still
// reads and writes by a bare name, each sorted with no repeats. When the text does not
// parse or bind, or a program does not compile without the modules of a Core, it
// returns as reads each channel in a folder that a kept reference of res, or a
// reference that Arc cannot read, binds, and no writes.
func (w Rewriter) Held(
	ctx context.Context,
	src Source,
	res Result,
) ([]Key, []Key, error) {
	reads, writes, analyzed, err := w.Channels(ctx, src)
	if err != nil {
		return nil, nil, err
	}
	if analyzed {
		return w.bare(res, reads), w.bare(res, writes), nil
	}
	reads, err = w.keptReads(ctx, src, res)
	return reads, nil, err
}

// Reads returns each channel that the text of src, which res rewrote, reads as
// w.Renames binds its names, and each channel in a folder that a kept reference of res,
// or a reference that Arc cannot read, binds, sorted with no repeats. When the text
// does not parse or bind, or a program does not compile, it returns only the latter.
func (w Rewriter) Reads(ctx context.Context, src Source, res Result) ([]Key, error) {
	reads, _, _, err := w.Channels(ctx, src)
	if err != nil {
		return nil, err
	}
	kept, err := w.keptReads(ctx, src, res)
	if err != nil {
		return nil, err
	}
	reads = append(reads, kept...)
	slices.Sort(reads)
	return slices.Compact(reads), nil
}

// keptReads returns each channel in a folder that a kept reference of res, or a
// reference of the text of src that Arc cannot read, binds, sorted with no repeats.
func (w Rewriter) keptReads(
	ctx context.Context,
	src Source,
	res Result,
) ([]Key, error) {
	unreadable, err := w.Unreadable(ctx, src)
	if err != nil {
		return nil, err
	}
	return w.Kept(slices.Concat(res.References, unreadable)), nil
}

// Kept returns each channel in a folder that a kept reference of refs binds, sorted
// with no repeats.
func (w Rewriter) Kept(refs []Reference) []Key {
	kept := make(set.Set[Key])
	for _, r := range refs {
		k, ok := w.Renames.Bound(r.Name)
		if !ok || !r.Kept {
			continue
		}
		if _, folded := w.Renames.Path(k); folded {
			kept.Add(k)
		}
	}
	keys := kept.Slice()
	slices.Sort(keys)
	return keys
}

// Channels returns the channels that the text of src reads and writes as w.Renames
// binds its names, each sorted with no repeats: of a program, those of its nodes and
// functions, of a graph function, those of its body, and of a calculation, those of its
// expression. It reports false when a program does not compile, or another text does
// not parse or bind.
func (w Rewriter) Channels(
	ctx context.Context,
	src Source,
) ([]Key, []Key, bool, error) {
	root := symbol.NewRoot(
		names{renames: w.Renames},
		w.Ambient,
		symbol.WithParserConfig(w.Config),
	)
	var held []types.Channels
	switch src.Form {
	case FormProgram, FormModule:
		var analyzed bool
		if held, analyzed = w.programChannels(ctx, src, root); !analyzed {
			return nil, nil, false, nil
		}
	case FormBody, FormCalculation:
		p, parsed, err := w.parse(ctx, src, src.Text, names{renames: w.Renames})
		if err != nil || !parsed {
			return nil, nil, false, err
		}
		p.analyze()
		c, err := p.channels()
		if err != nil {
			return nil, nil, false, err
		}
		held = []types.Channels{c}
	default:
		return nil, nil, false, errors.Newf("no channels of text form %d", src.Form)
	}
	reads, writes := make(set.Set[Key]), make(set.Set[Key])
	for _, c := range held {
		for id := range c.Read {
			if _, ok := w.Renames.channels[Key(id)]; ok {
				reads.Add(Key(id))
			}
		}
		for id := range c.Write {
			if _, ok := w.Renames.channels[Key(id)]; ok {
				writes.Add(Key(id))
			}
		}
	}
	r, wr := reads.Slice(), writes.Slice()
	slices.Sort(r)
	slices.Sort(wr)
	return r, wr, true, nil
}

// Named returns each channel that w.Renames binds to a bare identifier of the text of
// src, sorted with no repeats, whether or not the text parses or binds. An identifier
// that the text declares with the name of a channel also counts.
func (w Rewriter) Named(src Source) []Key {
	named := make(set.Set[Key])
	identity := func(i int) int { return i }
	identifiers(src.Text, w.Config, identity, func(_, _ int, name string) {
		if key, ok := w.Renames.Bound(name); ok {
			named.Add(key)
		}
	})
	keys := named.Slice()
	slices.Sort(keys)
	return keys
}

// bare returns, of keys, each channel in a folder that the text that res rewrote still
// reads by a bare name: Arc cannot read its path with w.Config, or res kept a reference
// of it. It keeps the order of keys.
func (w Rewriter) bare(res Result, keys []Key) []Key {
	kept := set.New(w.Kept(res.References)...)
	var bare []Key
	for _, k := range keys {
		path, ok := w.Renames.Path(k)
		if !ok {
			continue
		}
		if _, unreadable := parser.UnreadableHint(path, w.Config); unreadable ||
			kept.Contains(k) {
			bare = append(bare, k)
		}
	}
	return bare
}

// programChannels returns the channels of the nodes and functions of the program or
// module that src holds. It reports false when its text does not compile under root.
func (w Rewriter) programChannels(
	ctx context.Context,
	src Source,
	root *symbol.Symbol,
) ([]types.Channels, bool) {
	t, diag := text.Parse(text.Text{Raw: src.Text}, w.Config)
	if diag != nil {
		return nil, false
	}
	analyze := text.Analyze
	if src.Form == FormModule {
		analyze = text.AnalyzeModule
	}
	program, diag := analyze(ctx, t, root, w.Config)
	if diag != nil && !diag.Ok() {
		return nil, false
	}
	return channelsOf(program), true
}

// channelsOf returns the channels of each node and function of program.
func channelsOf(program ir.IR) []types.Channels {
	held := make([]types.Channels, 0, len(program.Nodes)+len(program.Functions))
	for _, n := range program.Nodes {
		held = append(held, n.Channels)
	}
	for _, f := range program.Functions {
		held = append(held, f.Channels)
	}
	return held
}
