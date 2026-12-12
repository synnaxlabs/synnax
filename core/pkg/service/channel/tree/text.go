// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tree

import (
	"cmp"
	"context"
	"slices"
	"sync"

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
)

// TextHolder reads and analyzes the text of one type of record that names channels in
// Arc text, such as a text-mode Arc or a calculation.
type TextHolder struct {
	// Written returns the records whose text a commit changed after since, each record
	// that the transaction snap reads through has written so far, and the stamp now.
	// Only a zero since reads the records of snap, and returns every record that holds
	// text. Called under a snapshot or the write lock, its answer agrees with what snap
	// reads.
	Written func(
		ctx context.Context,
		snap gorp.Snapshot,
		since uint64,
	) (ids []resource.ID, now uint64, err error)
	// Read returns the text of the record id as snap sees it, and false when snap holds
	// no text for it.
	Read func(
		ctx context.Context,
		snap gorp.Snapshot,
		id resource.ID,
	) (string, bool, error)
	// Analyze parses and analyzes src, the text of the record id, against snap, records
	// each lookup in lookups, and returns the scope at a line and column and whether
	// src parses. For src that does not parse, every position gets a root that holds
	// only the channels.
	Analyze func(
		ctx context.Context,
		snap gorp.Snapshot,
		lookups *resolver.Lookups,
		id resource.ID,
		src string,
	) (scopeAt func(line, column int) *symbol.Symbol, parsed bool, err error)
}

// textIndex holds the reference texts of the text of every holder record, as of the
// stamp of each holder type. It is safe for concurrent use. Its mutex is never held
// across a read of the store.
type textIndex struct {
	mu     sync.Mutex
	stamps map[resource.Type]uint64
	refs   map[resource.ID][]string
}

func newTextIndex() *textIndex {
	return &textIndex{
		stamps: make(map[resource.Type]uint64),
		refs:   make(map[resource.ID][]string),
	}
}

// stamp returns the stamp of the holder type t, zero when the index never read it.
func (x *textIndex) stamp(t resource.Type) uint64 {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.stamps[t]
}

// swap sets the reference texts of each record of refs, removing a record whose texts
// are nil, and the stamp of t, when now is newer than the stamp of t.
func (x *textIndex) swap(t resource.Type, now uint64, refs map[resource.ID][]string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if now <= x.stamps[t] {
		return
	}
	for id, r := range refs {
		if r == nil {
			delete(x.refs, id)
			continue
		}
		x.refs[id] = r
	}
	x.stamps[t] = now
}

// touched returns the records whose reference texts match.
func (x *textIndex) touched(match func(refs []string) bool) []resource.ID {
	x.mu.Lock()
	defer x.mu.Unlock()
	var ids []resource.ID
	for id, refs := range x.refs {
		if match(refs) {
			ids = append(ids, id)
		}
	}
	return ids
}

// referenceTexts returns the distinct texts of the references of src, lexed with cfg.
func referenceTexts(src string, cfg parser.Config) []string {
	refs := text.References(src, cfg)
	texts := make([]string, 0, len(refs))
	for _, r := range refs {
		texts = append(texts, r.Name.String())
	}
	slices.Sort(texts)
	return slices.Compact(texts)
}

// textConfig returns the config that the text of every holder lexes with.
func (s *Service) textConfig() parser.Config {
	return parser.Config{AllowDashedNames: !s.cfg.Channel.ShouldValidateNames()}
}

// Refresh brings the reference index of the text of every holder record up to date. It
// reads each holder's written records and their texts in one short snapshot, and lexes
// them after the snapshot ends, so it holds no lock while it lexes. The first call
// lexes every record; later calls lex only the records written since.
func (s *Service) Refresh(ctx context.Context) error {
	cfg := s.textConfig()
	for t, h := range s.cfg.TextHolders {
		since := s.index.stamp(t)
		var (
			now   uint64
			texts = make(map[resource.ID]*string)
		)
		if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			ids, n, err := h.Written(ctx, snap, since)
			if err != nil {
				return err
			}
			now = n
			for _, id := range ids {
				src, ok, err := h.Read(ctx, snap, id)
				if err != nil {
					return err
				}
				if ok {
					texts[id] = &src
				} else {
					texts[id] = nil
				}
			}
			return nil
		}); err != nil {
			return err
		}
		refs := make(map[resource.ID][]string, len(texts))
		for id, src := range texts {
			if src == nil {
				refs[id] = nil
				continue
			}
			refs[id] = referenceTexts(*src, cfg)
		}
		s.index.swap(t, now, refs)
	}
	return nil
}

// readable reports whether Arc reads each segment of path bare.
func (s *Service) readable(path string) bool {
	_, ok := parser.ChannelText(
		path,
		s.textConfig(),
		func(string) bool { return false },
	)
	return ok
}

// rebinds returns, sorted, each holder record whose text holds a bare reference that
// Arc binds, at its scope, to one of deleted at a path that Arc cannot read bare, as
// snap sees it. It reads the index, lexes under the caller's lock only the records
// written since the index's stamps, and analyzes only the records whose text holds such
// a name. It reads no path when no text can name one of deleted.
func (s *Service) rebinds(
	ctx context.Context,
	snap gorp.Snapshot,
	deleted []channel.Channel,
) ([]resource.ID, error) {
	// Each stamp is read before the index's texts, and the records written since it
	// after them, so the records written hold every change that a concurrent refresh
	// moves into the index between the two reads.
	stamps := make(map[resource.Type]uint64)
	for t := range s.cfg.TextHolders {
		stamps[t] = s.index.stamp(t)
	}
	named := make(set.Set[string], len(deleted))
	for _, ch := range deleted {
		named.Add(ch.Name)
	}
	touched := s.index.touched(func(refs []string) bool {
		return slices.ContainsFunc(refs, named.Contains)
	})
	var written []resource.ID
	for t, h := range s.cfg.TextHolders {
		ids, _, err := h.Written(ctx, snap, stamps[t])
		if err != nil {
			return nil, err
		}
		written = append(written, ids...)
	}
	if len(touched) == 0 && len(written) == 0 {
		return nil, nil
	}
	paths, err := channel.Paths(ctx, snap, deleted)
	if err != nil {
		return nil, err
	}
	names := s.unreadableNames(deleted, paths)
	if len(names) == 0 {
		return nil, nil
	}
	candidates := set.New(touched...)
	candidates.Add(written...)
	cfg := s.textConfig()
	var out []resource.ID
	for id := range candidates {
		if found, err := s.rebindsRecord(ctx, snap, cfg, id, names); err != nil {
			return nil, err
		} else if found {
			out = append(out, id)
		}
	}
	slices.SortFunc(out, func(a, b resource.ID) int {
		return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.Key, b.Key))
	})
	return out, nil
}

// rebindsRecord reports whether the text of the holder record id, as snap sees it,
// holds a bare reference that Arc binds to a channel of the keys that names maps its
// name to. It analyzes the text only when a bare reference holds such a name.
func (s *Service) rebindsRecord(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg parser.Config,
	id resource.ID,
	names map[string]set.Set[channel.Key],
) (bool, error) {
	h := s.cfg.TextHolders[id.Type]
	src, ok, err := h.Read(ctx, snap, id)
	if err != nil || !ok {
		return false, err
	}
	refs := text.References(src, cfg)
	if !slices.ContainsFunc(refs, func(r text.Reference) bool {
		_, named := names[r.Name.Head]
		return r.Name.Tail == "" && named
	}) {
		return false, nil
	}
	scopeAt, _, err := h.Analyze(ctx, snap, &resolver.Lookups{}, id, src)
	if err != nil {
		return false, err
	}
	return rebound(ctx, scopeAt, refs, names)
}

// unreadableNames maps the name of each of channels whose path, at the same index in
// paths, Arc cannot read bare to the keys of those channels.
func (s *Service) unreadableNames(
	channels []channel.Channel,
	paths []channel.Path,
) map[string]set.Set[channel.Key] {
	names := make(map[string]set.Set[channel.Key])
	for i, p := range paths {
		if s.readable(channel.PathTexts([]channel.Path{p})[0]) {
			continue
		}
		if names[p.Name] == nil {
			names[p.Name] = make(set.Set[channel.Key])
		}
		names[p.Name].Add(channels[i].Key())
	}
	return names
}

// rebound reports whether a bare reference of refs binds, at its scope, a channel of
// the keys that names maps its name to: a key match, so a local or a parameter of that
// name does not count.
func rebound(
	ctx context.Context,
	scopeAt func(line, column int) *symbol.Symbol,
	refs []text.Reference,
	names map[string]set.Set[channel.Key],
) (bool, error) {
	for _, r := range refs {
		keys, ok := names[r.Name.Head]
		if r.Name.Tail != "" || !ok {
			continue
		}
		ch, _, err := text.Bind(ctx, scopeAt(r.Line, r.Column), r.Name)
		if err != nil {
			return false, err
		}
		if ch != nil && keys.Contains(channel.Key(ch.ID)) {
			return true, nil
		}
	}
	return false, nil
}
