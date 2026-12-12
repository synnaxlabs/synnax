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
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
)

// PlanMove returns the plan of the move of the channels keys to the channel folder to,
// or out of any folder for nil, as seen by snap, with the picks of opts, and the token
// that ApplyMove checks. A channel that moves onto the path of a tombstone heals it.
// Each record that holds the deleted channel through a link that the heal moves is an
// entry with the effect retarget, or keep when picked, and the choices retarget and
// keep. The tombstone is an entry with the effect delete and its path, and offers no
// choice. A record that holds the deleted channel only through links that a heal leaves
// counts in Plan.Kept. A free index that the move deletes, as channel.Service.Displaced
// reports, is an entry with the effect delete, and offers no choice. Each Arc and
// calculation whose text names a moved channel by its path, or by a bare name when the
// move puts the channel in a folder, is an entry, as PlanRenameGroup lists it. A pick
// that no entry of its record offers, or a folder that is not a channel folder, fails
// with a validation error. pass is what PrepareMove prepared, or nil.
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
	p, _, _, err := s.planMove(ctx, snap, keys, to, pass, chosen)
	if err != nil {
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
	p, h, t, err := s.planMove(ctx, tx, keys, to, pass, chosen)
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
// or of the index that it takes along, it heals the tombstone at each new path with the
// defaults, as a move with no picks does.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	dispatchKey string,
	key channel.Key,
	acts ...channel.Action,
) ([]channel.Action, error) {
	before, err := s.reach(ctx, tx, key)
	if err != nil {
		return nil, err
	}
	w := s.cfg.Channel.NewWriter(tx).WithDispatchKey(dispatchKey)
	computed, err := w.Apply(ctx, key, acts...)
	if err != nil {
		return nil, err
	}
	after, err := s.retrieve(ctx, tx, channel.KeysFromChannels(before))
	if err != nil {
		return nil, err
	}
	var moved []channel.Key
	for _, b := range before {
		if a := after[b.Key()]; a.Name != b.Name || !sameGroup(a.Group, b.Group) {
			moved = append(moved, b.Key())
		}
	}
	if len(moved) == 0 {
		return computed, nil
	}
	if err = w.Heal(ctx, nil, moved...); err != nil {
		return nil, err
	}
	return computed, nil
}

// reach returns the channel with key and, when it has a free index of its own, that
// index, as snap sees them.
func (s *Service) reach(
	ctx context.Context,
	snap gorp.Snapshot,
	key channel.Key,
) ([]channel.Channel, error) {
	var ch channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	if !ch.Free() || ch.IsIndex || ch.LocalIndex == 0 {
		return []channel.Channel{ch}, nil
	}
	var idx channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(ch.Index())).
		Entry(&idx).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return []channel.Channel{ch, idx}, nil
}

// retrieve returns the channels with keys by key, as snap sees them.
func (s *Service) retrieve(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []channel.Key,
) (map[channel.Key]channel.Channel, error) {
	var channels []channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	byKey := make(map[channel.Key]channel.Channel, len(channels))
	for _, c := range channels {
		byKey[c.Key()] = c
	}
	return byKey, nil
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
// checked against pass.
func (s *Service) planMove(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []channel.Key,
	to *group.Key,
	pass *TextPass,
	chosen impact.Picks,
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
	h, err := s.planHeals(ctx, snap, moves, nil, &chosen)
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
	// a heal leaves.
	kept uint32
	// keep holds the records whose entries take keep.
	keep set.Set[resource.ID]
}

// planHeals returns the heals that moving each channel of moves to the folder that it
// maps to, and renaming each channel of renames to the name that it maps to, make, as
// snap sees them, with their entries and an entry with the effect delete for each free
// index that the move deletes. A holder's entry takes the pick of chosen, or offers no
// choice when chosen is nil.
func (s *Service) planHeals(
	ctx context.Context,
	snap gorp.Snapshot,
	moves map[channel.Key]*group.Key,
	renames map[channel.Key]string,
	chosen *impact.Picks,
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
			if record := s.cfg.RecordOf(holder); !listed.Contains(record) {
				kept.Add(record)
			}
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
