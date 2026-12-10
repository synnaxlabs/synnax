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
	"slices"
	"strings"

	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
)

// BareGuard is the channel resolver of a compile of text whose holder keeps the
// channels that the text reads, as an Arc keeps its lists. A bare name reads only a
// channel that is not in a folder, so text that reads a kept channel in a folder by its
// name would read another channel. Where the root of the compile cannot read the path
// of such a channel, BareGuard reads its name as that channel, and Check refuses the
// read. Check also refuses a bare name that reads a channel that is not kept, in place
// of a kept channel of the name that the text no longer reads.
type BareGuard struct {
	arc.SymbolResolver
	// kept holds the key of each kept channel.
	kept set.Set[channel.Key]
	// held holds each kept channel in a folder, by descending key.
	held []heldChannel
	root *symbol.Symbol
}

// heldChannel is a kept channel in a folder.
type heldChannel struct {
	key  channel.Key
	name string
	path string
}

// NewBareGuard returns a BareGuard over r for the kept channels of channels with keys,
// as snap holds them. It records their paths in lookups. A key that no channel holds is
// left out. Call Bind before the compile.
func NewBareGuard(
	ctx context.Context,
	channels *channel.Service,
	snap gorp.Snapshot,
	lookups *Lookups,
	r arc.SymbolResolver,
	keys []channel.Key,
) (*BareGuard, error) {
	held, err := heldChannels(ctx, channels, snap, keys)
	if err != nil {
		return nil, err
	}
	if len(keys) > 0 {
		lookups.Record(func(ctx context.Context, snap gorp.Snapshot) (bool, error) {
			again, err := heldChannels(ctx, channels, snap, keys)
			return slices.Equal(held, again), err
		})
	}
	return &BareGuard{SymbolResolver: r, kept: set.New(keys...), held: held}, nil
}

// heldChannels returns each channel of channels in a folder of keys, as snap holds it,
// by descending key.
func heldChannels(
	ctx context.Context,
	channels *channel.Service,
	snap gorp.Snapshot,
	keys []channel.Key,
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

// Check returns diagnostics for channels, those of each node and function of the
// compiled text. They name each kept channel in a folder that channels read or write by
// a bare name where the root cannot read its path, and each that channels no longer
// read or write while they read the channel of its bare name, which is not kept. It
// returns nil when there is none.
func (g *BareGuard) Check(ctx context.Context, channels []types.Channels) error {
	var diag diagnostics.Diagnostics
	for _, h := range g.held {
		if !uses(
			channels,
			func(key channel.Key, _ string) bool { return key == h.key },
		) {
			moved, err := g.moved(ctx, channels, h)
			if err != nil {
				return err
			}
			if moved {
				diag.Add(diagnostics.Error(&movedReadError{held: h}, nil))
			}
			continue
		}
		if !uses(channels, func(key channel.Key, name string) bool {
			return key == h.key && strings.IndexByte(name, channel.PathSeparator) < 0
		}) {
			continue
		}
		readable, err := g.root.ReadsPath(ctx, h.path)
		if err != nil {
			return err
		}
		if !readable {
			diag.Add(diagnostics.Error(
				&bareReadError{held: h, hint: g.root.PathHint(h.path)},
				nil,
			))
		}
	}
	if diag.Empty() {
		return nil
	}
	return &diag
}

// moved reports whether channels read or write the channel that the bare name of h
// reads, which is not kept. The resolver of g gives the answer that it gave the
// compile.
func (g *BareGuard) moved(
	ctx context.Context,
	channels []types.Channels,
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
		uses(
			channels,
			func(key channel.Key, _ string) bool { return key == bound },
		), nil
}

// uses reports whether one of channels reads or writes a channel whose key, and the
// name that the text reads it by, match accepts.
func uses(
	channels []types.Channels,
	match func(key channel.Key, name string) bool,
) bool {
	for _, c := range channels {
		for _, names := range []map[uint32]string{c.Read, c.Write} {
			for key, name := range names {
				if match(channel.Key(key), name) {
					return true
				}
			}
		}
	}
	return false
}

// bareReadError is a read of a kept channel in a folder by its bare name, where the
// text cannot read its path.
type bareReadError struct {
	held heldChannel
	hint string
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
	return e.hint + ", then write the path of the channel"
}

// movedReadError is a read of the channel of a bare name, which is not kept, in place
// of the kept channel of the name in a folder, which the text no longer reads.
type movedReadError struct{ held heldChannel }

// Error implements the error interface.
func (e *movedReadError) Error() string {
	return fmt.Sprintf(
		"%q now reads a channel that is not in a folder, but it read channel %q before",
		e.held.name,
		e.held.path,
	)
}

// GetHint implements the hint interface of diagnostics.
func (e *movedReadError) GetHint() string {
	return fmt.Sprintf(
		"write the path %q to read that channel. to read the channel that is not in a "+
			"folder, remove %q and save a text that builds with no errors. then add "+
			"%q again",
		e.held.path,
		e.held.name,
		e.held.name,
	)
}
