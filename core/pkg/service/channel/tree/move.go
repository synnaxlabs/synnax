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

// PlanMove returns the plan of the move of the channels keys to the channel folder to,
// or out of any folder for nil, as seen by snap, with the picks of opts, and the token
// that ApplyMove checks. A channel that moves onto the path of a tombstone heals it.
// Each record that holds the deleted channel through a link that the heal moves is an
// entry with the effect retarget, or keep when picked, and the choices retarget and
// keep. The tombstone is an entry with the effect delete and its path, and offers no
// choice. A record that holds the deleted channel only through links that a heal leaves
// counts in Plan.Kept when opts.Allowed accepts it. A free index that the move deletes,
// as channel.Service.Displaced reports, is an entry with the effect delete, and offers
// no choice. Each Arc and calculation whose text names a moved channel by its path, or
// by a bare name when the move puts the channel in a folder, is an entry, as
// PlanRenameGroup lists it. A pick that no entry of its record offers, or a folder that
// is not a channel folder, fails with a validation error. A move onto a name that is
// taken fails as channel.Service.CheckMove does, so a name whose holder opts.Allowed
// refuses fails only at the apply. pass is what PrepareMove prepared, or nil.
func (s *Service) PlanMove(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []channel.Key,
	to *group.Key,
	pass *TextPass,
	opts impact.PlanOptions,
) (impact.Plan, error) {
	chosen, err := impact.NewPicks(opts)
	if err != nil {
		return impact.Plan{}, err
	}
	p, _, _, err := s.planMove(ctx, snap, keys, to, pass, chosen, opts.Allowed)
	if err != nil {
		return impact.Plan{}, err
	}
	if err = s.cfg.Channel.CheckMove(ctx, snap, keys, to, opts.Allowed); err != nil {
		return impact.Plan{}, err
	}
	if p.Token, err = s.token(ctx, snap, moveChange, p); err != nil {
		return impact.Plan{}, err
	}
	return p, nil
}

// ApplyMove moves the channels keys to the channel folder to in tx, or out of any
// folder for nil, edits the text that names their paths, heals each tombstone at a new
// path, with the picks of opts, and deletes each free index, as PlanMove plans. It
// plans the move in tx, as PlanMove does, and fails with an impact.PlanChangedError
// before any write when opts.Token names another plan. An empty token skips the check.
// With no picks and no token, the plan it returns holds no entries; otherwise it holds
// the entries that it applied. A channel whose new path holds a channel that the plan
// does not delete fails the move, as channel.Writer.SetGroup does.
func (s *Service) ApplyMove(
	ctx context.Context,
	tx gorp.Tx,
	keys []channel.Key,
	to *group.Key,
	pass *TextPass,
	opts impact.ApplyOptions,
) (impact.Plan, error) {
	chosen, err := impact.NewPicks(impact.PlanOptions{Picks: opts.Picks})
	if err != nil {
		return impact.Plan{}, err
	}
	p, h, t, err := s.planMove(ctx, tx, keys, to, pass, chosen, opts.Allowed)
	if err != nil {
		return impact.Plan{}, err
	}
	if p, err = s.check(ctx, tx, moveChange, p, opts.Token); err != nil {
		return impact.Plan{}, err
	}
	w := s.cfg.Channel.NewWriter(tx)
	if err = w.SetGroup(ctx, to, keys...); err != nil {
		return impact.Plan{}, err
	}
	if err = t.apply(ctx, tx, s.cfg.TextHolders); err != nil {
		return impact.Plan{}, err
	}
	if err = h.apply(ctx, w, s.cfg.RecordOf); err != nil {
		return impact.Plan{}, err
	}
	if len(opts.Picks) == 0 && opts.Token == "" {
		return impact.Plan{Records: p.Records}, nil
	}
	return p, nil
}

// PrepareMove prepares the text part of the plan of the move of the channels keys to
// the folder to, outside the write lock, for PlanMove and ApplyMove.
func (s *Service) PrepareMove(
	ctx context.Context,
	keys []channel.Key,
	to *group.Key,
) (*TextPass, error) {
	return s.prepare(ctx, func(snap gorp.Snapshot) (change, error) {
		return s.movePaths(ctx, snap, keys, to)
	})
}

// Dispatch applies acts to the channel with key in tx, as channel.Writer.Apply does,
// with dispatchKey on their broadcast. When the actions change the path of the channel,
// or of the index that it takes along, it edits the text that names the old path, and
// heals the tombstone at each new path with the defaults, as an apply of the rename or
// move with no picks does. pass is what PrepareDispatch prepared, or nil.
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
	holders, err := s.checkTexts(ctx, tx, c, pass)
	if err != nil {
		return nil, err
	}
	_, t, err := mergeTexts(nil, holders, nil)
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

// dispatchChannelPaths returns the change of the apply of acts to the channel key, with
// the index that a move takes along, as snap sees it.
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
	m := pathMove{from: join(from, prev.Name), to: join(to, name)}
	m.bare = m.to
	c.channels[key] = m
	if !s.readable(m.to) {
		c.rebind = addRebind(c.rebind, prev.Name, key)
	}
	return c, nil
}

// sameGroup reports whether a and b name the same folder, or both name none.
func sameGroup(a, b *group.Key) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// planMove returns the plan of the move of keys to to with chosen, as PlanMove
// describes, with no token, the heals that applying it makes, and its text part,
// checked against pass. Plan.Kept counts only the records that allowed accepts, or
// each record when allowed is nil.
func (s *Service) planMove(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []channel.Key,
	to *group.Key,
	pass *TextPass,
	chosen impact.Picks,
	allowed func(resource.ID) (bool, error),
) (impact.Plan, healing, texting, error) {
	records := channel.ResourceIDsFromKeys(keys)
	if to != nil {
		_, folder, err := s.channelFolders(ctx, snap, []group.Key{*to})
		if err != nil {
			return impact.Plan{}, healing{}, texting{}, err
		}
		records = append(records, folder...)
	}
	moves := make(map[channel.Key]*group.Key, len(keys))
	for _, k := range keys {
		moves[k] = to
	}
	h, err := s.planHeals(ctx, snap, moves, nil, &chosen, allowed)
	if err != nil {
		return impact.Plan{}, healing{}, texting{}, err
	}
	c, err := s.movePaths(ctx, snap, keys, to)
	if err != nil {
		return impact.Plan{}, healing{}, texting{}, err
	}
	holders, err := s.checkTexts(ctx, snap, c, pass)
	if err != nil {
		return impact.Plan{}, healing{}, texting{}, err
	}
	entries, t, err := mergeTexts(h.entries, holders, &chosen)
	if err != nil {
		return impact.Plan{}, healing{}, texting{}, err
	}
	return impact.Plan{Records: records, Entries: entries, Kept: h.kept}, h, t, nil
}

// healing is the plan of the heals of a move, and what applying it leaves.
type healing struct {
	// heals are the heals that the move makes.
	heals []channel.Heal
	// entries are the entries of the records that hold a healed tombstone's deleted
	// channel, of the healed tombstones, and of the free indexes that the move deletes,
	// sorted by record.
	entries []impact.Entry
	// kept is the number of records that hold a deleted channel only through links that
	// a heal leaves, and that the caller can retrieve.
	kept uint32
	// keep holds the records whose entries take keep.
	keep set.Set[resource.ID]
}

// planHeals returns the heals that moving each channel of moves to the folder that it
// maps to, and renaming each channel of renames to the name that it maps to, make, as
// snap sees them, with their entries and an entry with the effect delete for each free
// index that the move deletes. A holder's entry takes the pick of chosen, or offers no
// choice when chosen is nil. kept counts only the records that allowed accepts, or each
// record when allowed is nil.
func (s *Service) planHeals(
	ctx context.Context,
	snap gorp.Snapshot,
	moves map[channel.Key]*group.Key,
	renames map[channel.Key]string,
	chosen *impact.Picks,
	allowed func(resource.ID) (bool, error),
) (healing, error) {
	displaced, err := s.cfg.Channel.Displaced(ctx, snap, moves)
	if err != nil {
		return healing{}, err
	}
	var h healing
	for _, k := range displaced {
		h.entries = append(h.entries, impact.Entry{
			Record: channel.ResourceID(k),
			Effect: impact.EffectDelete,
		})
	}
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
	kept := make(set.Set[resource.ID])
	for _, heal := range h.heals {
		for _, holder := range heal.Kept {
			record := s.cfg.RecordOf(holder)
			if listed.Contains(record) || kept.Contains(record) {
				continue
			}
			if allowed != nil {
				ok, err := allowed(record)
				if err != nil {
					return healing{}, err
				}
				if !ok {
					continue
				}
			}
			kept.Add(record)
		}
	}
	h.kept = uint32(len(kept))
	deleted, err := s.entries(ctx, snap, tombstones, impact.EffectDelete)
	if err != nil {
		return healing{}, err
	}
	h.entries = append(h.entries, deleted...)
	slices.SortFunc(h.entries, impact.CompareEntries)
	return h, nil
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
