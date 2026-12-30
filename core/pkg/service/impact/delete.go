// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact

import (
	"cmp"
	"context"
	"iter"
	"slices"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// planned is a plan with what Apply needs to carry it out.
type planned struct {
	Plan
	// cancels maps the record of each restrict entry to the error of its cancel.
	cancels map[resource.ID]gorp.RestrictError
	// restricts are the records of the restrict entries, in the order that the delete
	// reaches them.
	restricts []resource.ID
	// batches hold the delete of each type of record, in the order that Apply deletes
	// them: a batch that removes a holder of a record of another batch comes first, and
	// otherwise the order that the types first appear in the delete.
	batches []batch
	// kept holds the records that Kept counts.
	kept set.Set[resource.ID]
}

// batch is the delete of the records of one type.
type batch struct {
	deleter Deleter
	removed []resource.ID
	effects gorp.DeleteEffects
}

// CompareEntries orders entries by record type, then key.
func CompareEntries(a, b Entry) int {
	return compareRecords(a.Record, b.Record)
}

// planDelete plans the delete of records, as seen by snap, through the Deleter of each
// type. With listed false, it skips the Entries of each Deleter, whose entries offer no
// choice and so change no write. Kept counts only the records that allowed accepts, or
// each record when allowed is nil.
func (s *Service) planDelete(
	ctx context.Context,
	snap gorp.Snapshot,
	records []resource.ID,
	listed bool,
	allowed func(resource.ID) (bool, error),
) (planned, error) {
	var p planned
	for t, ids := range byType(records) {
		d, ok := s.cfg.Deleters[t]
		if !ok {
			return planned{}, errors.Wrapf(
				validate.ErrValidation,
				"impact cannot delete %s",
				ids[0],
			)
		}
		removed, effects, err := d.Plan(ctx, snap, ids)
		if err != nil {
			return planned{}, err
		}
		p.batches = append(
			p.batches,
			batch{deleter: d, removed: removed, effects: effects},
		)
	}
	// A Deleter plans its own type whole, so only another batch removes a holder.
	var removed map[resource.ID]int
	if len(p.batches) > 1 {
		removed = make(map[resource.ID]int)
		for i, b := range p.batches {
			for _, id := range b.removed {
				removed[id] = i
			}
		}
		if err := s.orderBatches(&p, removed); err != nil {
			return planned{}, err
		}
	}
	if err := s.addEntries(&p, removed, allowed); err != nil {
		return planned{}, err
	}
	if listed {
		if err := s.addListed(ctx, snap, &p); err != nil {
			return planned{}, err
		}
	}
	return p, nil
}

// addListed adds to p the Entries of the Deleter of each batch, less those of records
// that p removes and those whose notes an entry of p takes.
func (s *Service) addListed(ctx context.Context, snap gorp.Snapshot, p *planned) error {
	added := false
	for _, b := range p.batches {
		if b.deleter.Entries == nil {
			continue
		}
		more, err := b.deleter.Entries(ctx, snap, b.removed, b.effects)
		if err != nil {
			return err
		}
		for _, e := range more {
			if p.removes(e.Record) || s.foldNotes(p, e) {
				continue
			}
			p.Entries = append(p.Entries, e)
			added = true
		}
	}
	if added {
		slices.SortFunc(p.Entries, CompareEntries)
	}
	return nil
}

// orderBatches orders p.batches so that each batch that removes a holder of a record of
// another batch comes before that batch. Batches with no such link keep their order.
// removed maps each record that p removes to the index of its batch. A cycle of links
// fails, since no order deletes each holder first.
func (s *Service) orderBatches(p *planned, removed map[resource.ID]int) error {
	n := len(p.batches)
	// holds[i*n+j] reports that batch i removes a holder of a record of batch j.
	holds := make([]bool, n*n)
	waits := make([]int, n)
	for j, b := range p.batches {
		for _, effects := range [][]gorp.DeleteEffect{
			b.effects.Restricts,
			b.effects.Cascades,
			b.effects.Detaches,
			b.effects.Weak,
		} {
			for _, e := range effects {
				i, ok := removed[s.cfg.RecordOf(e.Holder)]
				if ok && i != j && !holds[i*n+j] {
					holds[i*n+j] = true
					waits[j]++
				}
			}
		}
	}
	ordered := make([]batch, 0, n)
	placed := make([]bool, n)
	for range n {
		next := -1
		for i := range n {
			if !placed[i] && waits[i] == 0 {
				next = i
				break
			}
		}
		if next < 0 {
			return errors.New("[impact] - the records hold each other in a cycle")
		}
		placed[next] = true
		ordered = append(ordered, p.batches[next])
		for j := range n {
			if holds[next*n+j] {
				waits[j]--
			}
		}
	}
	p.batches = ordered
	return nil
}

// addEntries gives each record that holds a record of p.batches one entry, for the
// first of its effects in the order restrict, cascade, detach, and counts in p.Kept
// each other record that keeps a weak link and that allowed accepts. A holder in
// removed gets neither, since p deletes it.
func (s *Service) addEntries(
	p *planned,
	removed map[resource.ID]int,
	allowed func(resource.ID) (bool, error),
) error {
	effectOf := s.addEffectEntries(p, removed)
	if err := s.countKept(p, removed, effectOf, allowed); err != nil {
		return err
	}
	slices.SortFunc(p.Entries, CompareEntries)
	return nil
}

// addEffectEntries gives each holder of a record of p.batches that is not in removed
// one entry, for the first of its effects in the order restrict, cascade, detach. It
// returns the effect of each record that gets an entry.
func (s *Service) addEffectEntries(
	p *planned,
	removed map[resource.ID]int,
) map[resource.ID]Effect {
	var restricts, cascades, detaches int
	for _, b := range p.batches {
		restricts += len(b.effects.Restricts)
		cascades += len(b.effects.Cascades)
		detaches += len(b.effects.Detaches)
	}
	p.cancels = make(map[resource.ID]gorp.RestrictError, restricts)
	if n := restricts + cascades + detaches; n > 0 {
		p.Entries = make([]Entry, 0, n)
	}
	effectOf := make(map[resource.ID]Effect, restricts+detaches)
	add := func(e gorp.DeleteEffect, effect Effect) (resource.ID, bool) {
		record := s.cfg.RecordOf(e.Holder)
		if effectOf[record] != "" || hasKey(removed, record) {
			return record, false
		}
		effectOf[record] = effect
		p.Entries = append(p.Entries, s.newEntry(p, record, effect))
		return record, true
	}
	for _, b := range p.batches {
		for _, e := range b.effects.Restricts {
			if id, ok := add(e, EffectRestrict); ok {
				p.restricts = append(p.restricts, id)
				p.cancels[id] = gorp.RestrictError{
					Target:    e.Target,
					Holder:    e.Holder,
					Reference: e.Reference,
				}
			}
		}
	}
	for _, b := range p.batches {
		for _, e := range b.effects.Cascades {
			add(e, EffectCascade)
		}
	}
	for _, b := range p.batches {
		for _, e := range b.effects.Detaches {
			add(e, EffectDetach)
		}
	}
	return effectOf
}

// newEntry returns the entry of record for effect. A restrict entry offers cancel; drop
// when Drops holds the type of record and each of its links to a removed record can
// drop; and delete only when the service has a Deleter for that type.
func (s *Service) newEntry(p *planned, record resource.ID, effect Effect) Entry {
	entry := Entry{Record: record, Effect: effect}
	if effect != EffectRestrict {
		return entry
	}
	entry.Choices = []Effect{EffectCancel}
	if s.droppable(p.batches, record) {
		entry.Choices = append(entry.Choices, EffectDrop)
	}
	if _, ok := s.cfg.Deleters[record.Type]; ok {
		entry.Choices = append(entry.Choices, EffectDelete)
	}
	entry.Default = new(EffectCancel)
	return entry
}

// countKept counts in p.Kept each holder of a weak link of p.batches that has no entry
// in effectOf, that is not in removed, and that allowed accepts. A nil allowed accepts
// each holder. It adds each holder it checks to effectOf with no effect, so it checks a
// holder once.
func (s *Service) countKept(
	p *planned,
	removed map[resource.ID]int,
	effectOf map[resource.ID]Effect,
	allowed func(resource.ID) (bool, error),
) error {
	p.kept = make(set.Set[resource.ID])
	for _, b := range p.batches {
		for _, e := range b.effects.Weak {
			record := s.cfg.RecordOf(e.Holder)
			if hasKey(effectOf, record) || hasKey(removed, record) {
				continue
			}
			effectOf[record] = ""
			if allowed != nil {
				ok, err := allowed(record)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
			}
			p.kept.Add(record)
			p.Kept++
		}
	}
	return nil
}

// foldNotes gives the notes of e, an entry that a Deleter adds beyond the holders, to
// the entry that p already gives its record, and reports true, so each record keeps one
// entry and a note never sets its effect. A record that p.Kept counts leaves the count,
// and foldNotes reports false, so e takes its place.
func (s *Service) foldNotes(p *planned, e Entry) bool {
	i := slices.IndexFunc(p.Entries, func(x Entry) bool { return x.Record == e.Record })
	if i < 0 {
		if p.kept.Contains(e.Record) {
			p.kept.Remove(e.Record)
			p.Kept--
		}
		return false
	}
	notes := slices.Concat(p.Entries[i].Notes, e.Notes)
	slices.Sort(notes)
	p.Entries[i].Notes = slices.Compact(notes)
	return true
}

// removes reports whether p deletes record, as a record of a batch or by a cascade.
func (p *planned) removes(record resource.ID) bool {
	if slices.ContainsFunc(p.Entries, func(e Entry) bool {
		return e.Record == record && e.Effect == EffectCascade
	}) {
		return true
	}
	return slices.ContainsFunc(p.batches, func(b batch) bool {
		return slices.Contains(b.removed, record)
	})
}

func hasKey[V any](m map[resource.ID]V, k resource.ID) bool {
	_, ok := m[k]
	return ok
}

// byType returns records grouped by type, the types in the order that they first
// appear.
func byType(records []resource.ID) iter.Seq2[resource.Type, []resource.ID] {
	return func(yield func(resource.Type, []resource.ID) bool) {
		var types []resource.Type
		of := make(map[resource.Type][]resource.ID, 1)
		for _, r := range records {
			if _, ok := of[r.Type]; !ok {
				types = append(types, r.Type)
			}
			of[r.Type] = append(of[r.Type], r)
		}
		for _, t := range types {
			if !yield(t, of[t]) {
				return
			}
		}
	}
}

// compareRecords orders records by type, then key.
func compareRecords(a, b resource.ID) int {
	return cmp.Or(
		strings.Compare(string(a.Type), string(b.Type)),
		strings.Compare(a.Key, b.Key),
	)
}

// SortedRecords returns records sorted by type, then key, with no repeats: the order in
// which Token hashes them. It does not change records.
func SortedRecords(records []resource.ID) []resource.ID {
	sorted := records
	if !slices.IsSortedFunc(records, compareRecords) {
		sorted = slices.SortedFunc(slices.Values(records), compareRecords)
	}
	return slices.CompactFunc(slices.Clone(sorted), func(a, b resource.ID) bool {
		return compareRecords(a, b) == 0
	})
}

// Token returns the token of p, the plan of a change to records: a hash of kind,
// values, the records in sorted order, and each entry's record, effect, path, and
// notes. kind names the change as its API arm does, so two kinds of change never share
// a token. values hold what the change holds beyond its records, such as the new name
// of a rename, and what the plan shows of its records, such as their current paths in
// the order of SortedRecords. The token detects a stale view, not a forged one, so it
// needs no cryptographic hash.
func Token(kind string, records []resource.ID, p Plan, values ...string) string {
	sorted := SortedRecords(records)
	h := content.NewHash()
	h.String(kind)
	h.Len(len(values))
	for _, v := range values {
		h.String(v)
	}
	h.Len(len(sorted))
	for _, r := range sorted {
		h.String(string(r.Type))
		h.String(r.Key)
	}
	h.Len(len(p.Entries))
	for _, e := range p.Entries {
		h.String(string(e.Record.Type))
		h.String(e.Record.Key)
		h.String(string(e.Effect))
		h.Bool(e.Path != nil)
		h.String(lo.FromPtr(e.Path))
		h.Len(len(e.Notes))
		for _, n := range e.Notes {
			h.String(string(n))
		}
	}
	return h.Sum()
}

// droppable reports whether the entry of record may take drop in the delete of batches:
// Drops holds the type of record, and each link of its holders to a record that the
// delete removes can drop.
func (s *Service) droppable(batches []batch, record resource.ID) bool {
	if !s.cfg.Drops.Contains(record.Type) {
		return false
	}
	holds := func(holder gorp.Target) bool { return s.cfg.RecordOf(holder) == record }
	for _, b := range batches {
		if _, err := b.effects.Drop(holds); err != nil {
			return false
		}
	}
	return true
}
