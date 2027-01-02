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
	"cmp"
	"context"
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// PathRename returns how text that a Core stored while a bare name matched a channel in
// any folder reads each channel name. channels holds each channel by key, and paths the
// path of each channel in a folder. A name reads the channel with the highest key that
// holds it, by its TextChannel.OldName when it has one. The new name of that channel is
// its path when it is in a folder, and its name when the text reads an old one or when
// Arc reads the name only in quotes. A rewrite keeps a reference on its name only when
// it is captured, when the format string around it cannot hold the path, or when the
// rewrite keeps the name (Rewriter.OldNames, Reference.Beside).
func PathRename(channels map[Key]TextChannel, paths map[Key]string) *Renames {
	r := &Renames{
		bound:       make(map[string]binding, len(channels)),
		channels:    make(map[Key]TextChannel, len(channels)),
		after:       make(map[string]Key),
		paths:       paths,
		independent: true,
	}
	for key, c := range channels {
		name := cmp.Or(c.OldName, c.Name)
		if b, ok := r.bound[name]; !ok || key > b.key {
			r.bound[name] = binding{key: key}
		}
		r.channels[key] = c
	}
	bindNewNames(r.bound, channels)
	for name, b := range r.bound {
		path, folded := paths[b.key]
		if !folded {
			c := channels[b.key]
			renamed := name != c.Name
			if renamed {
				r.after[c.Name] = b.key
			}
			r.bound[name] = binding{key: b.key, renamed: renamed || needsQuotes(name)}
			continue
		}
		r.bound[name] = binding{key: b.key, renamed: true}
		c := channels[b.key]
		c.Name = path
		r.channels[b.key] = c
		r.after[path] = b.key
	}
	return r
}

// bindNewNames binds in bound the TextChannel.Name of each channel of channels that has
// an OldName, when no channel holds that name yet.
func bindNewNames(bound map[string]binding, channels map[Key]TextChannel) {
	added := make(map[string]binding)
	for key, c := range channels {
		if c.OldName == "" {
			continue
		}
		if _, ok := bound[c.Name]; ok {
			continue
		}
		if b, ok := added[c.Name]; !ok || key > b.key {
			added[c.Name] = binding{key: key}
		}
	}
	maps.Copy(bound, added)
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

// Held returns each channel in a folder that the text of src, which res rewrote, still
// reads and writes by its name, each sorted with no repeats. When the text does not
// parse or bind, or a program does not compile without the modules of a Core, it
// returns as reads each channel in a folder that a kept reference of res binds, and no
// writes.
func (w Rewriter) Held(
	ctx context.Context,
	src Source,
	res Result,
) ([]Key, []Key, error) {
	reads, writes, analyzed, err := w.Channels(ctx, src)
	if err != nil {
		return nil, nil, err
	}
	kept := w.Kept(res.References)
	if !analyzed {
		return kept, nil, nil
	}
	bare := func(keys []Key) []Key {
		return lo.Filter(keys, func(k Key, _ int) bool {
			return slices.Contains(kept, k)
		})
	}
	return bare(reads), bare(writes), nil
}

// Reads returns each channel that the text of src, which res rewrote, reads as
// w.Renames binds its names, and each channel in a folder that a kept reference of res
// binds, sorted with no repeats. When the text does not parse or bind, or a program
// does not compile, it returns only the latter.
func (w Rewriter) Reads(ctx context.Context, src Source, res Result) ([]Key, error) {
	reads, _, _, err := w.Channels(ctx, src)
	if err != nil {
		return nil, err
	}
	reads = append(reads, w.Kept(res.References)...)
	slices.Sort(reads)
	return slices.Compact(reads), nil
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
	root := symbol.NewRoot(names{renames: w.Renames}, w.Ambient)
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

// Named returns each channel that w.Renames binds to a bare identifier or a quoted name
// of the text of src, sorted with no repeats, whether or not the text parses or binds.
// An identifier that the text declares with the name of a channel also counts.
func (w Rewriter) Named(src Source) []Key {
	named := make(set.Set[Key])
	identifiers(src.Text, w.Config, func(id identifier) {
		if key, ok := w.Renames.Bound(id.name); ok && !id.member {
			named.Add(key)
		}
	})
	keys := named.Slice()
	slices.Sort(keys)
	return keys
}

// programChannels returns the channels of the nodes and functions of the program or
// module that src holds. It reports false when its text does not compile under root.
func (w Rewriter) programChannels(
	ctx context.Context,
	src Source,
	root *symbol.Symbol,
) ([]types.Channels, bool) {
	cfg := w.stored()
	t, diag := text.Parse(text.Text{Raw: src.Text}, cfg)
	if diag != nil {
		return nil, false
	}
	analyze := text.Analyze
	if src.Form == FormModule {
		analyze = text.AnalyzeModule
	}
	program, diag := analyze(ctx, t, root, cfg)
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
