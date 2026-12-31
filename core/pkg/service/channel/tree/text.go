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
	"strings"
	"sync"

	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// TextHolder reads, analyzes, and edits the text of one type of record that names
// channels in Arc text, such as a text-mode Arc or a calculation.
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
	) (resolver.Text, bool, error)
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
	// Kept returns the keys of the channels that the last compile of the record id read
	// or wrote, as snap sees them.
	Kept func(
		ctx context.Context,
		snap gorp.Snapshot,
		id resource.ID,
	) ([]channel.Key, error)
	// Edit applies edits to the text of the record id in tx, through the record's
	// action log.
	Edit func(ctx context.Context, tx gorp.Tx, id resource.ID, edits []text.Edit) error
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

// touched returns the records whose reference texts match, and the stamp of each holder
// type that those texts are current to. It reads both under one lock, so a caller that
// plans the records written since the stamps misses no record that a concurrent refresh
// moves into the index.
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

// referenceTexts returns the distinct texts of the references of src, as Arc lexes
// them.
func referenceTexts(src string) []string {
	refs := text.References(src, parser.Config{})
	texts := make([]string, 0, len(refs))
	for _, r := range refs {
		texts = append(texts, r.Name.String())
	}
	slices.Sort(texts)
	return slices.Compact(texts)
}

// Refresh brings the reference index of the text of every holder record up to date. It
// reads each holder's written records and their texts in one short snapshot, and lexes
// them after the snapshot ends, so it holds no lock while it lexes. The first call
// lexes every record; later calls lex only the records written since.
func (s *Service) Refresh(ctx context.Context) error {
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
				t, ok, err := h.Read(ctx, snap, id)
				if err != nil {
					return err
				}
				if ok {
					texts[id] = &t.Source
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
			refs[id] = referenceTexts(*src)
		}
		s.index.swap(t, now, refs)
	}
	return nil
}

// holderText is the text plan of one holder record.
type holderText struct {
	// lookups records the read of the projects of the record, and the channel lookups
	// of the analysis of its text.
	lookups *resolver.Lookups
	// edits are the edits that the plan makes to the text.
	edits []text.Edit
	// notes are what the plan notes about the record, sorted.
	notes []impact.Note
}

// TextPass is the text part of a plan, prepared outside the write lock so that the plan
// or apply under the lock redoes only what changed since. With a nil TextPass, the plan
// or apply reads and plans under the lock each record that the reference index finds.
type TextPass struct {
	change  *changes
	stamps  map[resource.Type]uint64
	holders map[resource.ID]holderText
}

// prepare refreshes the index, computes the change with compute outside the write lock,
// and plans the text of each holder record that the change touches.
func (s *Service) prepare(
	ctx context.Context,
	compute func(snap gorp.Snapshot) (*changes, error),
) (*TextPass, error) {
	if err := s.Refresh(ctx); err != nil {
		return nil, err
	}
	p := &TextPass{}
	if err := s.cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		p.change, err = compute(snap)
		return err
	}); err != nil {
		return nil, err
	}
	if p.change.empty() {
		return p, nil
	}
	var ids []resource.ID
	ids, p.stamps = s.index.touched(p.change.touches())
	var err error
	if p.holders, err = s.planTexts(ctx, s.cfg.DB, p.change, ids); err != nil {
		return nil, err
	}
	return p, nil
}

// planTexts plans the text of each record of ids for c, against snap.
func (s *Service) planTexts(
	ctx context.Context,
	snap gorp.Snapshot,
	c *changes,
	ids []resource.ID,
) (map[resource.ID]holderText, error) {
	holders := make(map[resource.ID]holderText, len(ids))
	for _, id := range ids {
		h, ok, err := s.planText(ctx, snap, c, id)
		if err != nil {
			return nil, err
		}
		if ok {
			holders[id] = h
		}
	}
	return holders, nil
}

// planText plans the text of the record id for c, against snap. It returns false when
// snap holds no text for id.
func (s *Service) planText(
	ctx context.Context,
	snap gorp.Snapshot,
	c *changes,
	id resource.ID,
) (holderText, bool, error) {
	t, ok, err := s.cfg.TextHolders[id.Type].Read(ctx, snap, id)
	if err != nil || !ok {
		return holderText{}, false, err
	}
	return s.planSource(ctx, snap, c, id, t)
}

// planSource plans t, the text of the record id, for all, against snap.
func (s *Service) planSource(
	ctx context.Context,
	snap gorp.Snapshot,
	all *changes,
	id resource.ID,
	t resolver.Text,
) (holderText, bool, error) {
	ht := holderText{lookups: &resolver.Lookups{}}
	r, err := s.readersOf(ctx, snap, all, t)
	if err != nil {
		return holderText{}, false, err
	}
	ht.lookups.Record(func(ctx context.Context, snap gorp.Snapshot) (bool, error) {
		t, ok, err := s.cfg.TextHolders[id.Type].Read(ctx, snap, id)
		if err != nil || !ok {
			return false, err
		}
		again, err := s.readersOf(ctx, snap, all, t)
		return again == r, err
	})
	c, src := all.of(r), t.Source
	if c.empty() {
		return ht, true, nil
	}
	scopeAt, parsed, err := s.cfg.TextHolders[id.Type].Analyze(
		ctx,
		snap,
		ht.lookups,
		id,
		src,
	)
	if err != nil {
		return holderText{}, false, err
	}
	if ht.edits, err = s.editPaths(
		ctx,
		snap,
		ht.lookups,
		c,
		id,
		scopeAt,
		parsed,
		src,
	); err != nil {
		return holderText{}, false, err
	}
	rebinds, err := s.rebinds(
		ctx,
		snap,
		id,
		scopeAt,
		c.gone.references(src),
		c.gone,
	)
	if err != nil {
		return holderText{}, false, err
	}
	ht.notes = notesOf(!parsed, rebinds)
	return ht, true, nil
}

// notesOf returns the notes, in order, of a text that does not parse (unparsed), and of
// a text with a bare name that binds to another channel after the change (rebinds).
func notesOf(unparsed, rebinds bool) []impact.Note {
	notes := make(set.Set[impact.Note])
	if unparsed {
		notes.Add(impact.NoteUnparsed)
	}
	if rebinds {
		notes.Add(impact.NoteBareRebind)
	}
	return slices.Sorted(maps.Keys(notes))
}

// editPaths returns the edits that keep each path of src, the text of the record id, on
// its channel after c. It leaves the channels of misread alone.
func (s *Service) editPaths(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	c change,
	id resource.ID,
	scopeAt func(line, column int) *symbol.Symbol,
	parsed bool,
	src string,
) ([]text.Edit, error) {
	misread, err := s.misread(ctx, snap, lookups, c, id, scopeAt, src)
	if err != nil {
		return nil, err
	}
	edits, refused, err := text.EditPaths(
		ctx,
		src,
		parser.Config{},
		scopeAt,
		parsed,
		func(ref text.Reference, ch *symbol.Symbol) (string, bool) {
			if ch != nil && misread.Contains(channel.Key(ch.ID)) {
				return "", false
			}
			return c.to(ref, ch)
		},
	)
	if err != nil {
		return nil, err
	}
	// A handle holds no quote, so a format string can hold each path.
	if len(refused) > 0 {
		return nil, errors.Newf(
			"the text of %s cannot hold the new path of %s", id, refused[0].Name,
		)
	}
	return edits, nil
}

// readersOf returns the project of the record that holds t before and after c, as snap
// sees it. An output that c moves takes the record with it.
func (s *Service) readersOf(
	ctx context.Context,
	snap gorp.Snapshot,
	c *changes,
	t resolver.Text,
) (readers, error) {
	r := readers{before: lo.FromPtr(t.Project), after: lo.FromPtr(t.Project)}
	if t.Output == 0 {
		return r, nil
	}
	if m, ok := c.channels[t.Output]; ok {
		r.after = m.to.project
		return r, nil
	}
	if len(c.folders) == 0 {
		return r, nil
	}
	byKey, err := s.retrieve(ctx, snap, []channel.Key{t.Output})
	if err != nil {
		return readers{}, err
	}
	paths, err := channel.Paths(ctx, snap, slices.Collect(maps.Values(byKey)))
	if err != nil {
		return readers{}, err
	}
	for _, p := range paths {
		if to, ok := c.above(p.Folders, p.Handle); ok {
			r.after = to.project
		}
	}
	return r, nil
}

// misread returns each top-level channel that c moves and whose name in src, the text
// of the record id, resolver.BareGuard refuses. The name stands for a channel in a
// folder that the record keeps, so an edit to the new path of the top-level channel
// would let the text read it with no error.
func (s *Service) misread(
	ctx context.Context,
	snap gorp.Snapshot,
	lookups *resolver.Lookups,
	c change,
	id resource.ID,
	scopeAt func(line, column int) *symbol.Symbol,
	src string,
) (set.Set[channel.Key], error) {
	if len(c.channels) == 0 {
		return nil, nil
	}
	refs := text.References(src, parser.Config{})
	top, read, err := movedReads(ctx, c, scopeAt, refs)
	if err != nil || len(top) == 0 {
		return nil, err
	}
	keys, err := s.cfg.TextHolders[id.Type].Kept(ctx, snap, id)
	if err != nil {
		return nil, err
	}
	guard, err := resolver.NewBareGuard(
		ctx,
		s.cfg.Channel,
		snap,
		lookups,
		nil,
		keys,
		nil,
	)
	if err != nil {
		return nil, err
	}
	misread := make(set.Set[channel.Key])
	for key, name := range top {
		if guard.Refuses(name, key, read) {
			misread.Add(key)
		}
	}
	return misread, nil
}

// movedReads returns the name in refs of each top-level channel that c moves. When
// there is one, read holds each channel that refs read by a path through a folder.
func movedReads(
	ctx context.Context,
	c change,
	scopeAt func(line, column int) *symbol.Symbol,
	refs []text.Reference,
) (top map[channel.Key]string, read set.Set[channel.Key], err error) {
	bind := func(r text.Reference) (channel.Key, error) {
		ch, _, err := text.Bind(ctx, scopeAt(r.Line, r.Column), r.Name)
		if ch == nil {
			return 0, err
		}
		return channel.Key(ch.ID), err
	}
	inFolder := func(r text.Reference) bool {
		return strings.Contains(r.Name.String(), ".")
	}
	top = make(map[channel.Key]string)
	for _, r := range refs {
		if inFolder(r) {
			continue
		}
		key, err := bind(r)
		if err != nil {
			return nil, nil, err
		}
		if _, ok := c.channels[key]; ok {
			top[key] = r.Name.String()
		}
	}
	if len(top) == 0 {
		return nil, nil, nil
	}
	read = make(set.Set[channel.Key])
	for _, r := range refs {
		if !inFolder(r) {
			continue
		}
		key, err := bind(r)
		if err != nil {
			return nil, nil, err
		}
		read.Add(key)
	}
	return top, read, nil
}

// checkTexts returns the text plan of c against tx, under the write lock, from p. It
// plans again each holder written since p's stamps, the writes of tx included, and each
// holder of p whose lookups changed. When p is nil or p's change differs from c, it
// takes the index's stamps instead, and plans each other holder that the index finds
// for c.
func (s *Service) checkTexts(
	ctx context.Context,
	tx gorp.Snapshot,
	c *changes,
	p *TextPass,
) (map[resource.ID]holderText, error) {
	if c.empty() {
		return nil, nil
	}
	holders, stamps, touched := s.startTexts(c, p)
	written, err := s.planWritten(ctx, tx, c, holders, stamps)
	if err != nil {
		return nil, err
	}
	if err = s.planChanged(ctx, tx, c, holders); err != nil {
		return nil, err
	}
	for _, id := range touched {
		if written.Contains(id) {
			continue
		}
		ht, ok, err := s.planText(ctx, tx, c, id)
		if err != nil {
			return nil, err
		}
		if ok {
			holders[id] = ht
		}
	}
	return holders, nil
}

// startTexts returns the holders that p planned and p's stamps when p plans c, and
// otherwise no holders, the index's stamps, and the records that the index finds for c.
func (s *Service) startTexts(
	c *changes,
	p *TextPass,
) (map[resource.ID]holderText, map[resource.Type]uint64, []resource.ID) {
	if p != nil && p.change.equal(c) {
		return maps.Clone(p.holders), p.stamps, nil
	}
	ids, stamps := s.index.touched(c.touches())
	return make(map[resource.ID]holderText), stamps, ids
}

// planWritten plans again in holders, against tx, each record written since stamps, and
// returns the records that it read.
func (s *Service) planWritten(
	ctx context.Context,
	tx gorp.Snapshot,
	c *changes,
	holders map[resource.ID]holderText,
	stamps map[resource.Type]uint64,
) (set.Set[resource.ID], error) {
	touches := c.touches()
	written := make(set.Set[resource.ID])
	for t, h := range s.cfg.TextHolders {
		ids, _, err := h.Written(ctx, tx, stamps[t])
		if err != nil {
			return nil, err
		}
		written.Add(ids...)
		for _, id := range ids {
			delete(holders, id)
			src, ok, err := h.Read(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			if !ok || !touches(referenceTexts(src.Source)) {
				continue
			}
			if holders[id], _, err = s.planSource(ctx, tx, c, id, src); err != nil {
				return nil, err
			}
		}
	}
	return written, nil
}

// planChanged plans again in holders, against tx, each record whose lookups changed.
func (s *Service) planChanged(
	ctx context.Context,
	tx gorp.Snapshot,
	c *changes,
	holders map[resource.ID]holderText,
) error {
	for id, ht := range holders {
		same, err := ht.lookups.Unchanged(ctx, tx)
		if err != nil {
			return err
		}
		if same {
			continue
		}
		if holders[id], _, err = s.planText(ctx, tx, c, id); err != nil {
			return err
		}
	}
	return nil
}

// texting is the text part of a plan, and the records whose edits applying it writes.
type texting struct {
	holders map[resource.ID]holderText
	edited  set.Set[resource.ID]
}

// mergeTexts plans the text of c against snap from p, as checkTexts does. It returns
// entries with an entry for each record of that plan with an edit or a note, sorted by
// record with a record's text entry last, and the text part of the plan. A record with
// an edit takes update_text, and a record with only notes keeps its text. Neither
// offers a choice, so a pick of chosen leaves them, and fails with a validation error
// when no other entry of its record offers it.
func (s *Service) mergeTexts(
	ctx context.Context,
	snap gorp.Snapshot,
	c *changes,
	p *TextPass,
	entries []impact.Entry,
	chosen *impact.Picks,
) ([]impact.Entry, texting, error) {
	holders, err := s.checkTexts(ctx, snap, c, p)
	if err != nil {
		return nil, texting{}, err
	}
	var (
		texts  = make([]impact.Entry, 0, len(holders))
		edited = make(set.Set[resource.ID])
	)
	for id, ht := range holders {
		effect := impact.EffectKeep
		switch {
		case len(ht.edits) > 0:
			edited.Add(id)
			effect = impact.EffectUpdateText
		case len(ht.notes) == 0:
			continue
		}
		texts = append(texts, impact.Entry{Record: id, Effect: effect, Notes: ht.notes})
	}
	all := slices.Concat(entries, texts)
	slices.SortStableFunc(all, impact.CompareEntries)
	if chosen != nil {
		if err := chosen.Check(all); err != nil {
			return nil, texting{}, err
		}
	}
	return all, texting{holders: holders, edited: edited}, nil
}

// apply writes the edits of each record that t edits in tx through holders, in record
// order. Gorp records each edit as derived, since it follows from the change and is not
// a write that the request asked for.
func (t texting) apply(
	ctx context.Context,
	tx gorp.Tx,
	holders map[resource.Type]TextHolder,
) error {
	ids := t.edited.Slice()
	slices.SortFunc(ids, func(a, b resource.ID) int {
		return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.Key, b.Key))
	})
	for _, id := range ids {
		if err := gorp.Derive(tx, func() error {
			return holders[id.Type].Edit(ctx, tx, id, t.holders[id].edits)
		}); err != nil {
			return err
		}
	}
	return nil
}

// deleteRebinds returns each record of the holders of weak that rebinds reports for the
// delete of the channels of deleted that are in a folder.
func (s *Service) deleteRebinds(
	ctx context.Context,
	snap gorp.Snapshot,
	deleted []channel.Channel,
	weak []gorp.DeleteEffect,
) ([]resource.ID, error) {
	gone := make(names)
	for _, ch := range deleted {
		if ch.Group != nil {
			gone.add(ch)
		}
	}
	if len(gone) == 0 {
		return nil, nil
	}
	seen := make(set.Set[resource.ID])
	var out []resource.ID
	for _, e := range weak {
		id := s.cfg.RecordOf(e.Holder)
		h, ok := s.cfg.TextHolders[id.Type]
		if !ok || seen.Contains(id) {
			continue
		}
		seen.Add(id)
		t, ok, err := h.Read(ctx, snap, id)
		if err != nil {
			return nil, err
		}
		refs := gone.references(t.Source)
		if !ok || len(refs) == 0 {
			continue
		}
		scopeAt, _, err := h.Analyze(
			ctx, snap, &resolver.Lookups{}, id, t.Source,
		)
		if err != nil {
			return nil, err
		}
		if found, err := s.rebinds(ctx, snap, id, scopeAt, refs, gone); err != nil {
			return nil, err
		} else if found {
			out = append(out, id)
		}
	}
	return out, nil
}

// rebinds reports whether a name of refs, which the text of the record id holds without
// a folder, can bind another channel once the channels of gone lose their names. Until
// then resolver.BareGuard refuses the name, since the record keeps a channel in a
// folder that held it. A name that a local takes, or that reads a channel that the
// record keeps, cannot.
func (s *Service) rebinds(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
	scopeAt func(line, column int) *symbol.Symbol,
	refs []text.Reference,
	gone names,
) (bool, error) {
	if len(refs) == 0 {
		return false, nil
	}
	keys, err := s.cfg.TextHolders[id.Type].Kept(ctx, snap, id)
	if err != nil {
		return false, err
	}
	kept := set.New(keys...)
	for _, r := range refs {
		if !slices.ContainsFunc(keys, gone[r.Name.String()].Contains) {
			continue
		}
		ch, open, err := text.Bind(ctx, scopeAt(r.Line, r.Column), r.Name)
		if err != nil {
			return false, err
		}
		if open && (ch == nil || !kept.Contains(channel.Key(ch.ID))) {
			return true, nil
		}
	}
	return false, nil
}
