// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// DeleteEffect is what a delete does to one entry that holds an entry it removes.
type DeleteEffect struct {
	// Dependent is the entry that holds Target and the reference it holds it through.
	Dependent
	// Target is the entry that the delete removes.
	Target Target
}

func newDeleteEffect(ref registeredReference, holder, target Target) DeleteEffect {
	return DeleteEffect{
		Holder:    holder,
		Reference: ref.referenceID().Name,
		Kind:      ref.linkKind(),
		Tag:       ref.referenceTag(),
		Target:    target,
	}
}

func compareDeleteEffects(a, b DeleteEffect) int {
	return cmp.Or(
		strings.Compare(a.Holder.Table, b.Holder.Table),
		strings.Compare(a.Holder.Key, b.Holder.Key),
		strings.Compare(a.Reference, b.Reference),
		strings.Compare(a.Target.Table, b.Target.Table),
		strings.Compare(a.Target.Key, b.Target.Key),
	)
}

// DeleteEffects is what a delete would do to the entries that hold the entries it
// removes, through each reference and its OnDelete. Cascades lists each holder once,
// with its lowest reference and target, sorted by holder, reference, then target.
// Detaches, Restricts, Weak, and Drops list a holder once for each reference and
// target, in the order that the delete meets them, so one holder can be in several. A
// holder that the delete removes is only in Cascades.
type DeleteEffects struct {
	// Cascades are the entries that the delete would delete too.
	Cascades []DeleteEffect
	// Detaches are the entries that the delete would keep and rewrite, losing or
	// inlining a target.
	Detaches []DeleteEffect
	// Restricts are the entries that would fail the delete, since it does not remove
	// them.
	Restricts []DeleteEffect
	// Weak are the entries that the delete would keep unchanged, holding a target
	// through a Weak reference.
	Weak []DeleteEffect
	// Drops are the Restrict holders that Drop picked, which the delete would keep and
	// rewrite, losing the part that holds each target.
	Drops []DeleteEffect
	// fixed holds each reference of Restricts that has no Drop.
	fixed set.Set[ReferenceID]
	// tx is the transaction that planned the delete, nil for a snapshot.
	tx *txState
	// seq is the number of writes that tx had made when it planned the delete.
	seq uint64
	// version is the registry version when PlanDelete planned the delete.
	version uint64
	// table is the name of the table that the delete removes entries from.
	table string
	// keys holds, as a set.Set[K], the keys of the entries that the delete removes.
	keys any
}

// current reports whether e still describes the delete of the entries with keys from
// the table named table in tx. It holds when e planned that delete in tx with the
// references that r holds now, and no write of tx after the plan touched a Cascade
// holder of e, left another holder of e in place, Weak holders included, or left a link
// to an entry that the delete removes.
func current[K Key](e DeleteEffects, tx Tx, r *registry, table string, keys []K) bool {
	st := tx.txIdentity()
	if st == nil || st != e.tx || e.table != table || e.version != r.version.Load() {
		return false
	}
	if planned, ok := e.keys.(set.Set[K]); !ok || !sameKeys(planned, keys) {
		return false
	}
	changes := &st.changes
	if changes.seq == e.seq {
		return true
	}
	for i, effects := range [...][]DeleteEffect{
		e.Cascades,
		e.Detaches,
		e.Restricts,
		e.Weak,
		e.Drops,
	} {
		for _, d := range effects {
			at, written := changes.at[d.Holder]
			if !written || changes.entries[at].seq <= e.seq {
				continue
			}
			// A deleted Cascade holder no longer carries the walk to its own holders.
			if i == 0 || changes.entries[at].present {
				return false
			}
		}
	}
	var removed set.Set[Target]
	for _, c := range changes.entries {
		if c.seq <= e.seq || !c.present || len(c.after) == 0 {
			continue
		}
		if removed == nil {
			removed = removedBy(e, table, keys)
		}
		if slices.ContainsFunc(c.after, func(l Link) bool {
			return removed.Contains(l.Target)
		}) {
			return false
		}
	}
	return true
}

// removedBy returns the entries that the delete of keys from table with e removes.
func removedBy[K Key](e DeleteEffects, table string, keys []K) set.Set[Target] {
	removed := make(set.Set[Target], len(keys)+len(e.Cascades))
	for _, k := range keys {
		removed.Add(Target{Table: table, Key: FormatKey(k)})
	}
	for _, d := range e.Cascades {
		removed.Add(d.Holder)
	}
	return removed
}

// sameKeys reports whether keys, which holds no key twice, holds the keys of planned.
func sameKeys[K Key](planned set.Set[K], keys []K) bool {
	if len(keys) != len(planned) {
		return false
	}
	for _, k := range keys {
		if !planned.Contains(k) {
			return false
		}
	}
	return true
}

// PlanDelete returns what a delete of the entries with keys would do, as snap holds
// them, and writes nothing. It plans the keys that exist, once each, as the delete
// does, and follows its cascades, but it lists each Restrict holder instead of failing.
// It reads the holders of each entry from the committed reference indexes and the
// changes of snap, so through a Snapshot or the DB it can count a commit that came
// after snap opened; through a Tx it matches the delete. It fails as the delete does
// when the delete would change more than DB.MaxDeleteSize entries or an index failed to
// populate, and with a validation error when more than DB.MaxDeleteSize entries would
// refuse the delete.
func (t *Table[K, E]) PlanDelete(
	ctx context.Context,
	snap Snapshot,
	keys []K,
) (DeleteEffects, error) {
	if !t.registered {
		return DeleteEffects{}, nil
	}
	var (
		codec     = key.NewCodec[K](t.keyPrefix)
		formatted = make([]string, 0, len(keys))
		// existing holds each key whose entry exists.
		existing = make(set.Set[K], len(keys))
	)
	for _, k := range keys {
		if existing.Contains(k) {
			continue
		}
		held, err := t.has(snap, codec, k)
		if err != nil {
			return DeleteEffects{}, err
		}
		if held {
			existing.Add(k)
			formatted = append(formatted, FormatKey(k))
		}
	}
	effects, err := t.db.planDelete(ctx, snap, t.name, formatted)
	if err != nil || len(formatted) == 0 {
		return DeleteEffects{}, err
	}
	if st := snap.txIdentity(); st != nil {
		effects.tx, effects.seq = st, st.changes.seq
		effects.version = t.db.registry.version.Load()
		effects.table, effects.keys = t.name, existing
	}
	return effects, nil
}

// PlanDelete returns what a delete of the entries with the text keys keys from the
// table named table would do, as Table.PlanDelete does. It returns an error when no
// table with that name is open. No delete can take the result (Delete.Planned).
func (db *DB) PlanDelete(
	ctx context.Context,
	snap Snapshot,
	table string,
	keys []string,
) (DeleteEffects, error) {
	t, err := db.registry.table(table)
	if err != nil {
		return DeleteEffects{}, err
	}
	existing := make([]string, 0, len(keys))
	for _, k := range keys {
		held, err := t.exists(ctx, snap, k)
		if err != nil {
			return DeleteEffects{}, err
		}
		if held && !slices.Contains(existing, k) {
			existing = append(existing, k)
		}
	}
	return db.planDelete(ctx, snap, table, existing)
}

// planDelete walks the delete of the entries with keys, which all exist, from the table
// named table.
func (db *DB) planDelete(
	ctx context.Context,
	snap Snapshot,
	table string,
	keys []string,
) (DeleteEffects, error) {
	if len(keys) == 0 {
		return DeleteEffects{}, nil
	}
	w := newPlanWalk(table, keys, db.MaxDeleteSize)
	w.effects = new([Weak + 1][]DeleteEffect)
	if err := db.registry.walk(ctx, snap, w); err != nil {
		return DeleteEffects{}, err
	}
	kept := func(effects []DeleteEffect) []DeleteEffect {
		return slices.DeleteFunc(effects, func(e DeleteEffect) bool {
			return w.plan.contains(e.Holder)
		})
	}
	effects := DeleteEffects{
		Cascades: lowestPerHolder(w.effects[Cascade]),
		Detaches: kept(w.effects[Detach]),
		Weak:     kept(w.effects[Weak]),
	}
	effects.Restricts, effects.fixed = w.restricts()
	return effects, nil
}

// restricts returns the Restrict links whose holder the delete keeps, in the order that
// the walk met them, and those of their references that have no Drop.
func (w *planWalk) restricts() ([]DeleteEffect, set.Set[ReferenceID]) {
	var (
		effects []DeleteEffect
		fixed   = make(set.Set[ReferenceID])
	)
	for _, rs := range w.restrictions {
		if w.plan.contains(rs.dependent) {
			continue
		}
		effects = append(effects, newDeleteEffect(rs.ref, rs.dependent, rs.target))
		if !rs.ref.canDrop() {
			fixed.Add(rs.ref.referenceID())
		}
	}
	return effects, fixed
}

// Drop returns e with each effect in Restricts whose holder drop accepts moved to
// Drops. A delete planned with the result keeps each such holder and removes the part
// of it that holds each target, through the reference's Drop. Drop fails with a
// validation error when one of those references has no Drop.
func (e DeleteEffects) Drop(drop func(holder Target) bool) (DeleteEffects, error) {
	restricts, drops := e.Restricts[:0:0], slices.Clone(e.Drops)
	for _, r := range e.Restricts {
		if !drop(r.Holder) {
			restricts = append(restricts, r)
			continue
		}
		if e.fixed.Contains(ReferenceID{Table: r.Holder.Table, Name: r.Reference}) {
			return DeleteEffects{}, errors.Wrapf(
				validate.ErrValidation,
				"cannot drop %s %s from %s %s because it references it through %s, "+
					"which cannot drop",
				r.Target.Table,
				r.Target.Key,
				r.Holder.Table,
				r.Holder.Key,
				r.Reference,
			)
		}
		drops = append(drops, r)
	}
	e.Restricts, e.Drops = restricts, drops
	return e, nil
}

// lowestPerHolder sorts effects and keeps the first effect of each holder.
func lowestPerHolder(effects []DeleteEffect) []DeleteEffect {
	slices.SortFunc(effects, compareDeleteEffects)
	return slices.CompactFunc(effects, func(a, b DeleteEffect) bool {
		return a.Holder == b.Holder
	})
}
