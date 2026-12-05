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
	"maps"
	"slices"
	"sync"

	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
)

// TextHolder reads the text of one type of record that names channels in Arc text,
// such as an Arc or a calculated channel.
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

// touched returns the records whose reference texts match, and the stamp of each
// holder type that those texts are current to. It reads both under one lock, so a
// caller that plans the records written since the stamps misses no record that a
// concurrent refresh moves into the index.
func (x *textIndex) touched(
	match func(refs []string) bool,
) ([]resource.ID, map[resource.Type]uint64) {
	x.mu.Lock()
	defer x.mu.Unlock()
	var ids []resource.ID
	for id, refs := range x.refs {
		if match(refs) {
			ids = append(ids, id)
		}
	}
	return ids, maps.Clone(x.stamps)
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

// rebinds returns, sorted, each holder record that removed does not hold whose text
// holds a bare name of a channel of keys at a path that Arc cannot read bare, as snap
// sees it. It reads the index, and lexes under the caller's lock only the records
// written since the index's stamps.
func (s *Service) rebinds(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []channel.Key,
	removed []resource.ID,
) ([]resource.ID, error) {
	byKey, err := s.cfg.Channel.PathsByKeys(ctx, snap, keys)
	if err != nil {
		return nil, err
	}
	paths := slices.Collect(maps.Values(byKey))
	rebind := make(set.Set[string])
	for i, pathText := range channel.PathTexts(paths) {
		if !s.readable(pathText) {
			rebind.Add(paths[i].Name)
		}
	}
	if len(rebind) == 0 {
		return nil, nil
	}
	cfg := s.textConfig()
	touched, stamps := s.index.touched(func(refs []string) bool {
		return slices.ContainsFunc(refs, rebind.Contains)
	})
	candidates := set.New(touched...)
	for t, h := range s.cfg.TextHolders {
		ids, _, err := h.Written(ctx, snap, stamps[t])
		if err != nil {
			return nil, err
		}
		candidates.Add(ids...)
	}
	gone := set.New(removed...)
	var out []resource.ID
	for id := range candidates {
		if gone.Contains(id) {
			continue
		}
		src, ok, err := s.cfg.TextHolders[id.Type].Read(ctx, snap, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		for _, r := range text.References(src, cfg) {
			if r.Name.Tail == "" && rebind.Contains(r.Name.Head) {
				out = append(out, id)
				break
			}
		}
	}
	slices.SortFunc(out, func(a, b resource.ID) int {
		return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.Key, b.Key))
	})
	return out, nil
}
