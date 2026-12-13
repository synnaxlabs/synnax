// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resolver

import (
	"cmp"
	"context"
	"fmt"
	"iter"
	"slices"
	"strings"

	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"go.lsp.dev/protocol"
)

// BareGuard is the channel resolver of a compile of text whose holder keeps the
// channels that the text reads, as an Arc keeps its lists. A bare name reads only a
// channel that is not in a folder, so text that reads a kept channel in a folder by its
// name would read another channel. Where the stored compile cannot read the path of
// such a channel, BareGuard reads its name as that channel, and Check refuses the read.
// Check also refuses a bare name that reads a channel that is not kept, in place of a
// kept channel of the name that the text no longer reads.
type BareGuard struct {
	arc.SymbolResolver
	// kept holds the key of each kept channel.
	kept set.Set[channel.Key]
	// held holds each kept channel in a folder, by descending key.
	held []heldChannel
	// paths answers only whether the stored compile reads the path of a kept channel.
	// It is nil when the resolver of g answers as the stored compile does.
	paths arc.SymbolResolver
	root  *symbol.Symbol
}

// heldChannel is a kept channel in a folder.
type heldChannel struct {
	key  channel.Key
	name string
	path string
	// visible is true when the reader of the diagnostics of the guard may retrieve the
	// channel and each of its folders.
	visible bool
}

// NewBareGuard returns a BareGuard over r for the kept channels of channels with keys,
// as snap holds them. It records their paths in lookups. A key that no channel holds is
// left out. paths answers only whether the stored compile reads the path of a kept
// channel, for a root whose resolver r does not see every folder. It is nil when r
// answers as the stored compile does. allowed returns whether the reader of the
// diagnostics of the guard may retrieve a record, or is nil when any reader may
// retrieve each. A diagnostic names the path of a kept channel only when the root of
// the guard shows channel names (symbol.WithChannelNamesHidden) and allowed accepts the
// channel and its folders. Call Bind before the compile.
func NewBareGuard(
	ctx context.Context,
	channels *channel.Service,
	snap gorp.Snapshot,
	lookups *Lookups,
	r arc.SymbolResolver,
	paths arc.SymbolResolver,
	keys []channel.Key,
	allowed func(resource.ID) bool,
) (*BareGuard, error) {
	held, err := heldChannels(ctx, channels, snap, keys, allowed)
	if err != nil {
		return nil, err
	}
	if len(keys) > 0 {
		lookups.Record(func(ctx context.Context, snap gorp.Snapshot) (bool, error) {
			again, err := heldChannels(ctx, channels, snap, keys, allowed)
			return slices.Equal(held, again), err
		})
	}
	return &BareGuard{
		SymbolResolver: r,
		kept:           set.New(keys...),
		held:           held,
		paths:          paths,
	}, nil
}

// heldChannels returns each channel of channels in a folder of keys, as snap holds it,
// by descending key, and whether allowed accepts it and its folders.
func heldChannels(
	ctx context.Context,
	channels *channel.Service,
	snap gorp.Snapshot,
	keys []channel.Key,
	allowed func(resource.ID) bool,
) ([]heldChannel, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	var found []channel.Channel
	if err := channels.NewRetrieve().
		Where(func(channel.Retrieve) gorp.Filter[channel.Key, channel.Channel] {
			return gorp.MatchKeysFunc[channel.Key, channel.Channel](func(
				gorp.Context,
			) ([]channel.Key, error) {
				return keys, nil
			})
		}).
		Entries(&found).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	found = slices.DeleteFunc(
		found,
		func(c channel.Channel) bool { return c.Group == nil },
	)
	paths, err := channel.Paths(ctx, snap, found)
	if err != nil {
		return nil, err
	}
	held := make([]heldChannel, len(found))
	for i, path := range channel.PathTexts(paths) {
		held[i] = heldChannel{
			key:  found[i].Key(),
			name: found[i].Name,
			path: path,
			visible: allowed == nil ||
				(allowed(found[i].ResourceID()) && paths[i].Visible(allowed)),
		}
	}
	slices.SortFunc(
		held,
		func(a, b heldChannel) int { return cmp.Compare(b.key, a.key) },
	)
	return held, nil
}

// Bind makes root the root whose scope g reads paths in. Call it once, with the root
// that g resolves names for, before the compile.
func (g *BareGuard) Bind(root *symbol.Symbol) { g.root = root }

// Resolve reads name as the kept channel of that name with the highest key whose path
// the stored compile cannot read, and otherwise as the resolver of g reads it.
func (g *BareGuard) Resolve(ctx context.Context, name string) (*symbol.Symbol, error) {
	for _, h := range g.held {
		if h.name != name {
			continue
		}
		readable, err := g.readsPath(ctx, h)
		if err != nil {
			return nil, err
		}
		if !readable {
			return g.ResolveKey(ctx, uint32(h.key))
		}
	}
	return g.SymbolResolver.Resolve(ctx, name)
}

// Check returns diagnostics for the channels that the text of the compile read or wrote
// by name through the root of g (symbol.Symbol.ResolvedChannels). A module that the
// text imports reads through its own root, so its channels do not count. The
// diagnostics name each kept channel in a folder that the text reads by a bare name
// where the stored compile cannot read its path, and each that the text no longer reads
// while it reads the channel of its bare name, which is not kept. Each names the path
// of its channel only as NewBareGuard describes. locate returns the range of each read
// of a bare name in the text. Check places a diagnostic on each range of its name, and
// gives it no position when locate is nil or gives no range. Check returns nil when
// there is no diagnostic.
func (g *BareGuard) Check(
	ctx context.Context,
	locate func(name string) []protocol.Range,
) error {
	resolved := g.root.ResolvedChannels()
	return g.check(ctx, locate, func(yield func(channel.Key, string) bool) {
		for name, key := range resolved {
			if !yield(channel.Key(key), name) {
				return
			}
		}
	})
}

// CheckChannels returns the diagnostics of Check for channels, those of each function
// of a compiled graph, whose nodes read channels by key and not through g. The
// diagnostics have no position.
func (g *BareGuard) CheckChannels(
	ctx context.Context,
	channels []types.Channels,
) error {
	return g.check(ctx, nil, func(yield func(channel.Key, string) bool) {
		for _, c := range channels {
			for _, names := range []map[uint32]string{c.Read, c.Write} {
				for key, name := range names {
					if !yield(channel.Key(key), name) {
						return
					}
				}
			}
		}
	})
}

// check returns the diagnostics of Check for the channels that used yields, each with
// the name that the text reads it by, placed by locate.
func (g *BareGuard) check(
	ctx context.Context,
	locate func(name string) []protocol.Range,
	used iter.Seq2[channel.Key, string],
) error {
	var diag diagnostics.Diagnostics
	add := func(err error, name string) {
		d := diagnostics.Error(err, nil)
		var ranges []protocol.Range
		if locate != nil {
			ranges = locate(name)
		}
		if len(ranges) == 0 {
			diag.Add(d)
		}
		for _, r := range ranges {
			diag.Add(d.WithRange(r.Start, r.End))
		}
	}
	hidden := g.root.ChannelNamesHidden()
	for _, h := range g.held {
		shown := !hidden && h.visible
		if !uses(used, func(key channel.Key, _ string) bool { return key == h.key }) {
			moved, err := g.moved(ctx, used, h)
			if err != nil {
				return err
			}
			if moved {
				add(&movedReadError{held: h, shown: shown}, h.name)
			}
			continue
		}
		if !uses(used, func(key channel.Key, name string) bool {
			return key == h.key && strings.IndexByte(name, channel.PathSeparator) < 0
		}) {
			continue
		}
		readable, err := g.readsPath(ctx, h)
		if err != nil {
			return err
		}
		if readable {
			continue
		}
		e := &bareReadError{held: h, shown: shown}
		if shown {
			e.hint = g.root.PathHint(h.path)
		} else if e.topLevel, err = g.topLevel(ctx, h.name); err != nil {
			return err
		}
		add(e, h.name)
	}
	if diag.Empty() {
		return nil
	}
	return &diag
}

// readsPath reports whether the stored compile of the text reads the path of h.
func (g *BareGuard) readsPath(ctx context.Context, h heldChannel) (bool, error) {
	if g.paths == nil {
		return g.root.ReadsPath(ctx, h.path)
	}
	return g.root.ReadsPathIn(ctx, h.path, g.paths)
}

// topLevel reports whether a channel that is not in a folder has name, as the resolver
// of g gave the compile.
func (g *BareGuard) topLevel(ctx context.Context, name string) (bool, error) {
	_, err := g.SymbolResolver.Resolve(ctx, name)
	if errors.Is(err, query.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// moved reports whether used reads or writes the channel that the bare name of h reads,
// which is not kept. The resolver of g gives the answer that it gave the compile.
func (g *BareGuard) moved(
	ctx context.Context,
	used iter.Seq2[channel.Key, string],
	h heldChannel,
) (bool, error) {
	sym, err := g.SymbolResolver.Resolve(ctx, h.name)
	if errors.Is(err, query.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	bound := channel.Key(sym.ID)
	return !g.kept.Contains(bound) &&
		uses(used, func(key channel.Key, _ string) bool { return key == bound }), nil
}

// uses reports whether used yields a channel whose key, and the name that the text
// reads it by, match accepts.
func uses(
	used iter.Seq2[channel.Key, string],
	match func(key channel.Key, name string) bool,
) bool {
	for key, name := range used {
		if match(key, name) {
			return true
		}
	}
	return false
}

// editorHint is the hint of a guard diagnostic that names no path.
const editorHint = "open it in the editor to see the channel and how to fix it"

// bareReadError is a read of a kept channel in a folder by its bare name, where the
// text cannot read its path. When shown is false, it names only the bare name.
type bareReadError struct {
	held  heldChannel
	shown bool
	// hint is how to make the path readable, when shown.
	hint string
	// topLevel is true when a channel that is not in a folder has the name.
	topLevel bool
}

// Error implements the error interface.
func (e *bareReadError) Error() string {
	if e.shown {
		return fmt.Sprintf(
			"%q reads channel %q, but a bare name now reads only a channel that is "+
				"not in a folder",
			e.held.name,
			e.held.path,
		)
	}
	msg := fmt.Sprintf(
		"%q read a channel in a folder that Arc cannot read by its path, but a bare "+
			"name now reads only a channel that is not in a folder",
		e.held.name,
	)
	if !e.topLevel {
		msg += ", and no such channel has the name"
	}
	return msg
}

// GetHint implements the hint interface of diagnostics.
func (e *bareReadError) GetHint() string {
	if !e.shown {
		return editorHint
	}
	return e.hint + ", then write the path of the channel"
}

// movedReadError is a read of the channel of a bare name, which is not kept, in place
// of the kept channel of the name in a folder, which the text no longer reads. When
// shown is false, it names only the bare name.
type movedReadError struct {
	held  heldChannel
	shown bool
}

// Error implements the error interface.
func (e *movedReadError) Error() string {
	if !e.shown {
		return fmt.Sprintf(
			"%q now reads a channel that is not in a folder, but it read a channel in "+
				"a folder before",
			e.held.name,
		)
	}
	return fmt.Sprintf(
		"%q now reads a channel that is not in a folder, but it read channel %q before",
		e.held.name,
		e.held.path,
	)
}

// GetHint implements the hint interface of diagnostics.
func (e *movedReadError) GetHint() string {
	if !e.shown {
		return editorHint
	}
	return fmt.Sprintf(
		"write the path %q to read that channel. to read the channel that is not in a "+
			"folder, remove %q and save a text that builds with no errors. then add "+
			"%q again",
		e.held.path,
		e.held.name,
		e.held.name,
	)
}
