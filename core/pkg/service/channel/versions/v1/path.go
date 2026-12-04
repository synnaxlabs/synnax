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

	"github.com/synnaxlabs/arc/analyzer/codes"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/diagnostics"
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

// pathClash reports whether name is a path that is also the member of a module that the
// scope at imports, so that at reads the member or neither.
func pathClash(ctx context.Context, at *symbol.Symbol, name string) (bool, error) {
	head, tail, ok := strings.Cut(name, ".")
	if !ok {
		return false, nil
	}
	_, err := at.ResolveName(
		ctx,
		parser.Name{Head: head, Tail: tail},
		symbol.WithoutUsageTracking,
	)
	if err == nil {
		return false, nil
	}
	if diagnostics.Error(err, nil).Code == codes.PathClash.Code {
		return true, nil
	}
	return false, err
}

// Channels returns the channels that the text of src reads and writes as w.Renames
// binds its names, each sorted with no repeats: of a program, those of its nodes and
// functions, and of a graph function, those of its body. It returns none when the text
// does not parse. It reads no calculation.
func (w Rewriter) Channels(ctx context.Context, src Source) ([]Key, []Key, error) {
	root := symbol.NewRoot(names{renames: w.Renames}, w.Ambient)
	var held []types.Channels
	switch src.Form {
	case FormProgram:
		t, diag := text.Parse(text.Text{Raw: src.Text}, w.Config)
		if diag != nil {
			return nil, nil, nil
		}
		program, _ := text.Analyze(ctx, t, root, w.Config)
		held = channelsOf(program)
	case FormBody:
		p, parsed, err := w.parse(ctx, src, src.Text, names{renames: w.Renames})
		if err != nil || !parsed {
			return nil, nil, err
		}
		p.analyze()
		held = []types.Channels{p.scope.Channels}
	default:
		return nil, nil, errors.Newf("no channels of text form %d", src.Form)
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
	return r, wr, nil
}

// Bare returns, of keys, each channel in a folder that the text that res rewrote still
// reads by a bare name: Arc cannot read its path with w.Config, or res kept a reference
// of it. It keeps the order of keys.
func (w Rewriter) Bare(res Result, keys []Key) []Key {
	kept := make(set.Set[Key])
	for _, r := range res.References {
		if k, ok := w.Renames.Bound(r.Name); ok && r.Kept {
			kept.Add(k)
		}
	}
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
