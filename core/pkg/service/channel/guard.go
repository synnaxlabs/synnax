// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/diagnostics"
)

// BareGuard is the channel resolver of a compile of text whose holder keeps the
// channels that the text reads, as an Arc keeps its lists. A bare name reads only a
// channel that is not in a folder, so text that reads a kept channel in a folder by its
// name would read another channel. Where the root of the compile cannot read the path
// of such a channel, BareGuard reads its name as that channel, and Check refuses the
// read.
type BareGuard struct {
	arc.SymbolResolver
	cfg parser.Config
	// held holds each kept channel in a folder, by descending key.
	held []heldChannel
	root *symbol.Symbol
}

// heldChannel is a kept channel in a folder.
type heldChannel struct {
	key  Key
	name string
	path string
}

// NewBareGuard returns a BareGuard over r for the kept channels with keys, as snap
// holds them, for text read with cfg. It records their paths in lookups. A key that no
// channel holds is left out. Call Bind before the compile.
func (s *Service) NewBareGuard(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *Lookups,
	r arc.SymbolResolver,
	cfg parser.Config,
	keys []Key,
) (*BareGuard, error) {
	held, err := s.heldChannels(ctx, snap, keys)
	if err != nil {
		return nil, err
	}
	if len(keys) > 0 {
		lookups.Record(func(ctx context.Context, snap gorp.Snapshot) (bool, error) {
			again, err := s.heldChannels(ctx, snap, keys)
			return slices.Equal(held, again), err
		})
	}
	return &BareGuard{SymbolResolver: r, cfg: cfg, held: held}, nil
}

// heldChannels returns each channel in a folder of keys, as snap holds it, by
// descending key.
func (s *Service) heldChannels(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
) ([]heldChannel, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	var channels []Channel
	if err := s.NewRetrieve().
		Where(func(Retrieve) gorp.Filter[Key, Channel] {
			return gorp.MatchKeysFunc[Key, Channel](func(gorp.Context) ([]Key, error) {
				return keys, nil
			})
		}).
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	channels = slices.DeleteFunc(
		channels,
		func(c Channel) bool { return c.Group == nil },
	)
	paths, err := Paths(ctx, snap, channels)
	if err != nil {
		return nil, err
	}
	held := make([]heldChannel, len(channels))
	for i, path := range PathTexts(paths) {
		held[i] = heldChannel{
			key:  channels[i].Key(),
			name: channels[i].Name,
			path: path,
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
// the root cannot read, and otherwise as the resolver of g reads it.
func (g *BareGuard) Resolve(ctx context.Context, name string) (*symbol.Symbol, error) {
	for _, h := range g.held {
		if h.name != name {
			continue
		}
		readable, err := g.root.ReadsPath(ctx, h.path)
		if err != nil {
			return nil, err
		}
		if !readable {
			return g.ResolveKey(ctx, uint32(h.key))
		}
	}
	return g.SymbolResolver.Resolve(ctx, name)
}

// Check returns diagnostics that name each kept channel that channels, those of each
// node and function of the compiled text, read or write by a bare name, where the root
// cannot read the path of the channel. It returns nil when there is none.
func (g *BareGuard) Check(ctx context.Context, channels []types.Channels) error {
	var diag diagnostics.Diagnostics
	for _, h := range g.held {
		if !readsBare(channels, h.key) {
			continue
		}
		readable, err := g.root.ReadsPath(ctx, h.path)
		if err != nil {
			return err
		}
		if !readable {
			diag.Add(diagnostics.Error(&bareReadError{held: h, cfg: g.cfg}, nil))
		}
	}
	if diag.Empty() {
		return nil
	}
	return &diag
}

// readsBare reports whether one of channels reads or writes the channel with key by a
// name with no path separator.
func readsBare(channels []types.Channels, key Key) bool {
	for _, c := range channels {
		for _, names := range []map[uint32]string{c.Read, c.Write} {
			if name, ok := names[uint32(key)]; ok &&
				strings.IndexByte(name, pathSeparator) < 0 {
				return true
			}
		}
	}
	return false
}

// bareReadError is a read of a kept channel in a folder by its bare name, where the
// text cannot read its path.
type bareReadError struct {
	held heldChannel
	cfg  parser.Config
}

// Error implements the error interface.
func (e *bareReadError) Error() string {
	return fmt.Sprintf(
		"%q reads channel %q, but a bare name now reads only a channel that is not "+
			"in a folder",
		e.held.name,
		e.held.path,
	)
}

// GetHint implements the hint interface of diagnostics.
func (e *bareReadError) GetHint() string {
	hint, unreadable := parser.UnreadableHint(e.held.path, e.cfg)
	if !unreadable {
		folder := e.held.path[:strings.IndexByte(e.held.path, pathSeparator)]
		hint = fmt.Sprintf(
			"an imported module holds a member at the path. rename the folder %q",
			folder,
		)
	}
	return hint + ", then write the path of the channel"
}
