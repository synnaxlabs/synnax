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
	"context"
	"slices"
	"strings"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Retarget moves every reference that points at an entry whose key moves holds, so that
// it points at the entry that moves maps the key to, through the Retarget of each
// reference, in one transaction. Every move applies at once, so two entries can swap
// their holders. It writes each holder with a checked write and then runs the holder
// table's OnRewrite. It leaves every entry in place, so the caller can delete the old
// ones next. RetargetOnly limits it to the references that it accepts, RetargetKeep
// leaves the holders that it accepts, and RetargetFromMissing lets a moved key have no
// entry.
//
// Retarget fails with a validation error when a key moves to itself, when a reference
// that holds a moved key has no Retarget, when a holder's key would change, when it
// would rewrite more entries than the DB's MaxDeleteSize, or when a rewritten holder
// fails its write check. It fails with the error of a reference's Retarget, and with
// query.ErrNotFound when a target does not exist, or a moved key does not exist without
// RetargetFromMissing. It waits for each reference's index to populate, or for ctx to
// end, and fails if one failed to populate.
func (t *Table[K, E]) Retarget(
	ctx context.Context,
	tx Tx,
	moves map[K]K,
	opts ...RetargetOption,
) error {
	checkForNilTx("Table.Retarget", tx)
	var o retargetOptions
	for _, opt := range opts {
		opt(&o)
	}
	froms := make([]Target, 0, len(moves))
	targets := make(map[Target]Target, len(moves))
	for from, to := range moves {
		if from == to {
			return errors.Wrapf(
				validate.ErrValidation,
				"cannot retarget %s %s to itself",
				t.name,
				FormatKey(from),
			)
		}
		f := NewTarget(t.name, from)
		froms = append(froms, f)
		targets[f] = NewTarget(t.name, to)
	}
	slices.SortFunc(froms, func(a, b Target) int {
		return strings.Compare(a.Key, b.Key)
	})
	return inTx(ctx, tx, func(tx Tx) error {
		for _, f := range froms {
			keys := []string{f.Key, targets[f].Key}
			if o.fromMissing {
				keys = keys[1:]
			}
			for _, k := range keys {
				ok, err := t.exists(ctx, tx, k)
				if err != nil {
					return err
				}
				if !ok {
					return errors.Wrapf(
						query.ErrNotFound,
						"%s %s does not exist",
						t.name,
						k,
					)
				}
			}
		}
		return t.db.registry.retarget(ctx, tx, froms, targets, o, t.db.MaxDeleteSize)
	})
}

// MoveFunc returns the target that each target of held moves to. One reference with tag
// holds them. A target that maps to the zero Target leaves the entry, and one that the
// map does not hold stays.
type MoveFunc func(
	ctx context.Context,
	tx Tx,
	tag uint8,
	held []Target,
) (map[Target]Target, error)

// MoveTargets moves the targets of e as move says, through the Retarget and the Detach
// of each reference. It writes nothing, so call it before a create of e. It skips each
// reference with no Retarget, and does nothing when move is nil. It fails with the
// error
// of move or of a Retarget, and when a target must leave a reference with no Detach.
func (t *Table[K, E]) MoveTargets(
	ctx context.Context,
	tx Tx,
	e E,
	move MoveFunc,
) error {
	if move == nil {
		return nil
	}
	for _, ref := range t.references {
		held := ref.targets(e)
		if len(held) == 0 || !ref.canRetarget() {
			continue
		}
		to, err := move(ctx, tx, ref.referenceTag(), held)
		if err != nil {
			return err
		}
		moves := make(map[Target]Target, len(to))
		for from, target := range to {
			if target != (Target{}) {
				moves[from] = target
				continue
			}
			if !ref.canDetach() {
				id := ref.referenceID()
				return errors.Newf(
					"%s of %s cannot drop %s: it has no Detach",
					id.Name, id.Table, from.Key,
				)
			}
			ref.detachTarget(e, from)
		}
		if len(moves) == 0 {
			continue
		}
		if err = ref.retargetTargets(ctx, tx, e, moves); err != nil {
			return err
		}
	}
	return nil
}

// retarget implements registeredTable.
func (t *Table[K, E]) retarget(
	ctx context.Context,
	tx Tx,
	k string,
	refs []int,
	from Target,
	moves map[Target]Target,
) error {
	pk, e, err := t.entry(ctx, tx, k)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if err = t.references[ref].retargetTargets(ctx, tx, e, moves); err != nil {
			return err
		}
	}
	if e.GorpKey() != pk {
		return errors.Wrapf(
			validate.ErrValidation,
			"cannot retarget %s %s because the key of %s %s holds it",
			from.Table,
			from.Key,
			t.name,
			k,
		)
	}
	w := t.writer(tx, checkAll)
	w.derived = true
	w.relationsDeferred = true
	if err = w.Set(ctx, e); err != nil || t.onRewrite == nil {
		return err
	}
	return t.onRewrite(ctx, tx, e)
}

// checkRelations implements registeredTable.
func (t *Table[K, E]) checkRelations(
	ctx context.Context,
	tx Tx,
	k string,
	refs []int,
) error {
	_, e, err := t.entry(ctx, tx, k)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if err = t.references[ref].checkRelations(ctx, tx, t, e); err != nil {
			return err
		}
	}
	return nil
}

// retargetHolder is an entry that holds a moved target, with the first target that it
// holds and the indexes of the references through which it holds a moved target.
type retargetHolder struct {
	entry Target
	from  Target
	refs  []int
}

// retarget moves every holder of each of froms to the target that moves maps it to. It
// finds every holder before it rewrites one, so a reference with no Retarget fails the
// call before it changes anything, and it rewrites each holder once. It checks unique
// and acyclic references once every holder is rewritten, so a swap or a chain passes.
// It fails when it would rewrite more than limit entries.
func (r *registry) retarget(
	ctx context.Context,
	tx Tx,
	froms []Target,
	moves map[Target]Target,
	o retargetOptions,
	limit int,
) error {
	holders, err := r.retargetHolders(ctx, tx, froms, o, limit)
	if err != nil {
		return err
	}
	for _, h := range holders {
		table, err := r.table(h.entry.Table)
		if err != nil {
			return err
		}
		if err = table.retarget(
			ctx,
			tx,
			h.entry.Key,
			h.refs,
			h.from,
			moves,
		); err != nil {
			return err
		}
	}
	for _, h := range holders {
		table, err := r.table(h.entry.Table)
		if err != nil {
			return err
		}
		if err = table.checkRelations(ctx, tx, h.entry.Key, h.refs); err != nil {
			return err
		}
	}
	return nil
}

// retargetHolders returns each entry that holds one of froms and that o does not keep,
// once, with the references through which it holds them that o moves.
func (r *registry) retargetHolders(
	ctx context.Context,
	tx Tx,
	froms []Target,
	o retargetOptions,
	limit int,
) ([]retargetHolder, error) {
	holders := holderSet{indexOf: make(map[Target]int)}
	for _, from := range froms {
		for _, ref := range r.referencesTo(from.Table) {
			id := ref.referenceID()
			if o.only != nil && !o.only(id) {
				continue
			}
			deps, err := ref.dependentsOf(ctx, tx, from)
			if err != nil {
				return nil, err
			}
			for _, k := range deps {
				dep := Target{Table: id.Table, Key: k}
				if o.keep != nil && o.keep(dep) {
					continue
				}
				if !ref.canRetarget() {
					return nil, errors.Wrapf(
						validate.ErrValidation,
						"cannot retarget %s %s because %s %s references it through "+
							"%s, which cannot retarget",
						from.Table,
						from.Key,
						dep.Table,
						dep.Key,
						id.Name,
					)
				}
				if holders.add(dep, from, ref.index()) > limit {
					return nil, errors.Wrapf(
						validate.ErrValidation,
						"retargeting %s %s would change more than %d entries",
						from.Table,
						from.Key,
						limit,
					)
				}
			}
		}
	}
	return holders.holders, nil
}

// holderSet holds each holder of a retarget once, in the order that it was found.
type holderSet struct {
	holders []retargetHolder
	indexOf map[Target]int
}

// add records that entry holds from through the reference at index ref, and returns the
// number of holders.
func (s *holderSet) add(entry, from Target, ref int) int {
	i, ok := s.indexOf[entry]
	if !ok {
		i = len(s.holders)
		s.indexOf[entry] = i
		s.holders = append(s.holders, retargetHolder{entry: entry, from: from})
	}
	if !slices.Contains(s.holders[i].refs, ref) {
		s.holders[i].refs = append(s.holders[i].refs, ref)
	}
	return len(s.holders)
}

// RetargetOption configures a call of Table.Retarget.
type RetargetOption func(*retargetOptions)

type retargetOptions struct {
	// only reports whether the call moves the holders of a reference. Nil moves all.
	only func(ReferenceID) bool
	// keep reports whether the call leaves a holder on its target. Nil leaves none.
	keep func(Target) bool
	// fromMissing lets a moved key have no entry.
	fromMissing bool
}

// RetargetOnly makes a Retarget move only the holders of the references that only
// accepts. A holder through any other reference keeps its target, and such a reference
// need not have a Retarget.
func RetargetOnly(only func(ReferenceID) bool) RetargetOption {
	return func(o *retargetOptions) { o.only = only }
}

// RetargetKeep makes a Retarget leave each holder that keep accepts on its target,
// through every reference. Such a holder need not have a Retarget.
func RetargetKeep(keep func(holder Target) bool) RetargetOption {
	return func(o *retargetOptions) { o.keep = keep }
}

// RetargetFromMissing lets a Retarget move the holders of a key that no entry holds,
// such as the key of a deleted entry that weak references still hold. The key that it
// moves to must still exist.
func RetargetFromMissing() RetargetOption {
	return func(o *retargetOptions) { o.fromMissing = true }
}

// RetargetEach returns s with each element whose target to holds as a key pointed at
// the target that to maps it to, through point. target returns the target of an
// element. A moved element whose new target another element holds is dropped, so a
// move never adds a repeat. It returns s itself when no element moves.
func RetargetEach[E any, T comparable](
	s []E,
	to map[T]T,
	target func(E) T,
	point func(e *E, t T),
) []E {
	held := make(set.Set[T], len(s))
	moved := false
	for _, e := range s {
		if _, ok := to[target(e)]; ok {
			moved = true
		} else {
			held.Add(target(e))
		}
	}
	if !moved {
		return s
	}
	out := make([]E, 0, len(s))
	for _, e := range s {
		t, ok := to[target(e)]
		if !ok {
			out = append(out, e)
			continue
		}
		if held.Contains(t) {
			continue
		}
		held.Add(t)
		point(&e, t)
		out = append(out, e)
	}
	return out
}
