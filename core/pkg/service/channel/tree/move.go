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
	"context"
	"maps"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"golang.org/x/text/unicode/norm"
)

// Dispatch applies acts to the channel with key in tx, as channel.Writer.Apply does,
// with dispatchKey on their broadcast. When the actions change the path of the channel,
// it edits the text that names the old path, and heals the tombstone at each new path
// with the defaults, as an apply of the rename or move with no picks does. pass is what
// PrepareDispatch prepared, or nil.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	dispatchKey string,
	key channel.Key,
	pass *TextPass,
	acts ...channel.Action,
) ([]channel.Action, error) {
	c, err := s.dispatchChannelPaths(ctx, tx, key, acts)
	if err != nil {
		return nil, err
	}
	_, t, err := s.mergeTexts(ctx, tx, c, pass, nil, nil)
	if err != nil {
		return nil, err
	}
	w := s.cfg.Channel.NewWriter(tx).WithDispatchKey(dispatchKey)
	computed, err := w.Apply(ctx, key, acts...)
	if err != nil {
		return nil, err
	}
	if len(c.channels) == 0 {
		return computed, nil
	}
	if err = t.apply(ctx, tx, s.cfg.TextHolders); err != nil {
		return nil, err
	}
	if err = w.Heal(ctx, nil, slices.Sorted(maps.Keys(c.channels))...); err != nil {
		return nil, err
	}
	return computed, nil
}

// PrepareDispatch prepares the text part of Dispatch's apply of acts to the channel
// key, outside the write lock. It returns nil when no channel has the key, which
// Dispatch then refuses.
func (s *Service) PrepareDispatch(
	ctx context.Context,
	key channel.Key,
	acts ...channel.Action,
) (*TextPass, error) {
	p, err := s.prepare(ctx, func(snap gorp.Snapshot) (change, error) {
		return s.dispatchChannelPaths(ctx, snap, key, acts)
	})
	if errors.Is(err, query.ErrNotFound) {
		return nil, nil
	}
	return p, err
}

// dispatchChannelPaths returns the change of the apply of acts to the channel key, as
// snap sees it.
func (s *Service) dispatchChannelPaths(
	ctx context.Context,
	snap gorp.Snapshot,
	key channel.Key,
	acts []channel.Action,
) (change, error) {
	var prev channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&prev).
		Exec(ctx, snap); err != nil {
		return change{}, err
	}
	next, err := channel.Reduce(prev, acts...)
	if err != nil {
		return change{}, err
	}
	name := norm.NFC.String(next.Name)
	if sameGroup(prev.Group, next.Group) {
		return s.renamePaths(ctx, snap, key, name)
	}
	if next.Group != nil {
		exists, err := s.cfg.Group.NewRetrieve().
			Where(group.MatchKeys(*next.Group)).
			Exists(ctx, snap)
		if err != nil || !exists {
			// The channel writer refuses a move into a folder that does not exist.
			return change{}, err
		}
	}
	c, err := s.movePaths(ctx, snap, []channel.Key{key}, next.Group)
	if err != nil || name == prev.Name {
		return c, err
	}
	from, err := folderPath(ctx, snap, prev.Group)
	if err != nil {
		return change{}, err
	}
	to, err := folderPath(ctx, snap, next.Group)
	if err != nil {
		return change{}, err
	}
	c.channels[key] = pathMove{from: join(from, prev.Name), to: join(to, name)}
	return c, nil
}

// sameGroup reports whether a and b name the same folder, or both name none.
func sameGroup(a, b *group.Key) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// healing is the plan of the heals of a move, and what applying it leaves.
type healing struct {
	// heals are the heals that the move makes.
	heals []channel.Heal
	// entries are the entries of the records that hold a healed tombstone's deleted
	// channel, and of the healed tombstones, sorted by record.
	entries []impact.Entry
	// kept is the number of records that hold a deleted channel only through links that
	// a heal leaves, and that the caller can retrieve.
	kept uint32
	// keep holds the records whose entries take keep.
	keep set.Set[resource.ID]
}

// planHeals returns the heals that moving each channel of moves to the folder that it
// maps to, and renaming each channel of renames to the name that it maps to, make, as
// snap sees them, with their entries. A holder's entry takes the pick of chosen, or
// offers no choice when chosen is nil. kept counts only the records that allowed
// accepts, or each record when allowed is nil.
func (s *Service) planHeals(
	ctx context.Context,
	snap gorp.Snapshot,
	moves map[channel.Key]*group.Key,
	renames map[channel.Key]string,
	chosen *impact.Picks,
	allowed func(resource.ID) (bool, error),
) (healing, error) {
	var (
		h   healing
		err error
	)
	if h.heals, err = s.cfg.Channel.Heals(ctx, snap, moves, renames); err != nil {
		return healing{}, err
	}
	listed := make(set.Set[resource.ID])
	tombstones := make([]channel.Tombstone, len(h.heals))
	for i, heal := range h.heals {
		tombstones[i] = heal.Tombstone
		for _, holder := range heal.Holders {
			record := s.cfg.RecordOf(holder)
			if listed.Contains(record) {
				continue
			}
			e := impact.Entry{Record: record, Effect: impact.EffectRetarget}
			if chosen != nil {
				e.Choices = []impact.Effect{impact.EffectRetarget, impact.EffectKeep}
				e.Default = new(impact.EffectRetarget)
				e.Effect = chosen.Of(e)
			}
			listed.Add(record)
			if e.Effect == impact.EffectKeep {
				if h.keep == nil {
					h.keep = make(set.Set[resource.ID])
				}
				h.keep.Add(record)
			}
			h.entries = append(h.entries, e)
		}
	}
	if h.kept, err = s.countKept(h.heals, listed, allowed); err != nil {
		return healing{}, err
	}
	deleted, err := s.entries(ctx, snap, tombstones, impact.EffectDelete)
	if err != nil {
		return healing{}, err
	}
	h.entries = append(h.entries, deleted...)
	slices.SortFunc(h.entries, impact.CompareEntries)
	return h, nil
}

// countKept returns the count of the records that heals keep, less those in listed and
// those that allowed does not accept. A nil allowed accepts each record.
func (s *Service) countKept(
	heals []channel.Heal,
	listed set.Set[resource.ID],
	allowed func(resource.ID) (bool, error),
) (uint32, error) {
	kept := make(set.Set[resource.ID])
	for _, heal := range heals {
		for _, holder := range heal.Kept {
			record := s.cfg.RecordOf(holder)
			if listed.Contains(record) || kept.Contains(record) {
				continue
			}
			if allowed != nil {
				ok, err := allowed(record)
				if err != nil {
					return 0, err
				}
				if !ok {
					continue
				}
			}
			kept.Add(record)
		}
	}
	return uint32(len(kept)), nil
}

// apply heals each channel of h in the transaction of w, and leaves on the deleted
// channel each holder whose record takes keep, by recordOf.
func (h healing) apply(
	ctx context.Context,
	w channel.Writer,
	recordOf func(gorp.Target) resource.ID,
) error {
	if len(h.heals) == 0 {
		return nil
	}
	keys := make([]channel.Key, len(h.heals))
	for i, heal := range h.heals {
		keys[i] = heal.Channel
	}
	var keep func(gorp.Target) bool
	if len(h.keep) > 0 {
		keep = func(holder gorp.Target) bool { return h.keep.Contains(recordOf(holder)) }
	}
	return w.Heal(ctx, keep, keys...)
}
