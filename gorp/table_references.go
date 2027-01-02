// Copyright 2027 Synnax Labs, Inc.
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
	"strconv"

	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/gorp/internal/keyset"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// register validates the table's references and adds the table to its DB's registry.
// A table with no references and no unique index joins the registry only when named is
// true.
func (t *Table[K, E]) register(named bool) error {
	if !named && len(t.references) == 0 && len(t.uniques) == 0 {
		return nil
	}
	names := make(set.Set[string], len(t.references))
	for i, r := range t.references {
		err := r.validate(t.name)
		if err == nil && names.Contains(r.Name()) {
			err = validate.PathedError(
				errors.Wrap(
					validate.ErrValidation,
					"names another reference of the table",
				),
				"name",
			)
		}
		if err != nil {
			return validate.PathedError(err, t.name, "references", strconv.Itoa(i))
		}
		if r.ownerReference() {
			if t.owner != nil {
				return validate.PathedError(
					errors.Wrap(
						validate.ErrValidation,
						"is the second Owner reference of the table",
					),
					t.name, "references", strconv.Itoa(i), "owner",
				)
			}
			t.owner = r
		}
		names.Add(r.Name())
		r.bind(t.name, i)
	}
	if err := t.db.registry.register(t.name, t.keyPrefix, t); err != nil {
		return err
	}
	t.registered = true
	return nil
}

// registerIndexes adds the table's unique indexes to their spaces, and then its
// references to its indexes and to its DB's registry. A failed join adds no reference,
// so no delete waits for the reference index of a table that failed to open. Call it
// after the table's migrations: a delete that follows a reference waits for its index
// to populate, which starts only after them.
func (t *Table[K, E]) registerIndexes() error {
	if err := t.joinSpaces(); err != nil {
		return err
	}
	refs := make([]registeredReference, len(t.references))
	for i, r := range t.references {
		refs[i] = r
		t.indexes = append(t.indexes, r)
	}
	return t.db.registry.addReferences(refs)
}

// joinSpaces adds the table's unique indexes to their spaces, all of them or none, so
// that no check waits for the index of a table that failed to open.
func (t *Table[K, E]) joinSpaces() error {
	r := t.db.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	spaces := make(set.Set[string], len(t.uniques))
	for _, u := range t.uniques {
		if spaces.Contains(u.spaceName()) {
			return errors.Newf(
				"[gorp] - table %s already has an index in space %q",
				t.name,
				u.spaceName(),
			)
		}
		spaces.Add(u.spaceName())
		if err := u.canJoin(r); err != nil {
			return err
		}
	}
	for _, u := range t.uniques {
		u.join(r, t.name, t.keyPrefix)
	}
	return nil
}

// unregister removes the table and its references from its DB's registry.
func (t *Table[K, E]) unregister() {
	if t.reserved {
		t.db.registry.free(t.typeName)
		t.reserved = false
	}
	if !t.registered {
		return
	}
	t.db.registry.unregister(t.name, t.keyPrefix, func(r *registry) {
		for _, u := range t.uniques {
			u.leave(r)
		}
	})
	t.registered = false
}

// writerChecks are the checks that a Writer of a Table runs on each entry it sets.
type writerChecks uint8

const (
	// checkReferences checks the references of each entry.
	checkReferences writerChecks = 1 << iota
	// checkUnique checks the values of the unique indexes of the table.
	checkUnique
	// checkAll runs every check.
	checkAll = checkReferences | checkUnique
)

// writer returns a Writer that stages against the indexes of every open table of E on
// the table's key prefix and runs checks on each entry it sets. A table outside the
// registry writes as a Writer with no table does.
func (t *Table[K, E]) writer(tx Tx, checks writerChecks) Writer[K, E] {
	if !t.registered {
		return wrapWriter[K, E](tx, "", t.keyPrefix, nil)
	}
	w := wrapWriter[K, E](tx, t.name, t.keyPrefix, nil)
	w.references = t.references
	if checks&checkReferences != 0 && len(t.references) > 0 {
		w.table = t
	}
	if checks&checkUnique != 0 {
		w.uniques = t.uniques
	}
	return w
}

// canonical implements registeredTable.
func (t *Table[K, E]) canonical(k string) bool {
	normal, ok := t.normalize(k)
	return ok && normal == k
}

// normalize implements registeredTable.
func (t *Table[K, E]) normalize(k string) (string, bool) {
	pk, err := key.Parse[K](k)
	if err != nil {
		return "", false
	}
	return key.Format(pk), true
}

// exists implements registeredTable.
func (t *Table[K, E]) exists(
	ctx context.Context,
	snap Snapshot,
	k string,
) (bool, error) {
	pk, err := key.Parse[K](k)
	if err != nil {
		return false, err
	}
	return t.has(snap, key.NewCodec[K](t.keyPrefix), pk)
}

// has reports whether snap holds the entry with key k, which codec encodes.
func (t *Table[K, E]) has(snap Snapshot, codec key.Codec[K], k K) (bool, error) {
	_, closer, err := snap.Get(codec.Encode(k))
	if errors.Is(err, query.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err = closer.Close(); err != nil {
		return false, err
	}
	return true, nil
}

// links implements registeredTable.
func (t *Table[K, E]) links(
	ctx context.Context,
	snap Snapshot,
	k string,
) ([]Link, error) {
	_, e, err := t.entry(ctx, snap, k)
	if err != nil {
		return nil, err
	}
	return t.LinksIn(e), nil
}

// LinksIn returns the links that e holds. It reads only e, which need not be stored.
func (t *Table[K, E]) LinksIn(e E) []Link {
	var out []Link
	for _, r := range t.references {
		out = r.links(out, e)
	}
	return out
}

// deleteKeys implements registeredTable.
func (t *Table[K, E]) deleteKeys(ctx context.Context, tx Tx, keys []string) error {
	pks, err := parseKeys[K](keys)
	if err != nil {
		return err
	}
	w := t.writer(tx, 0)
	w.derived = true
	if err = w.Delete(ctx, pks...); err != nil || !t.idempotencyData {
		return err
	}
	return t.Idempotency().ClearData(ctx, tx, pks)
}

// issues implements registeredTable.
func (t *Table[K, E]) issues() bool { return t.issuedKey != nil }

// issued implements registeredTable.
func (t *Table[K, E]) issued(k string) (bool, error) {
	pk, err := key.Parse[K](k)
	if err != nil {
		return false, err
	}
	return t.issuedKey(pk), nil
}

// release implements registeredTable.
func (t *Table[K, E]) release(tx Tx, keys []string) error {
	for _, u := range t.uniques {
		if err := u.release(tx, keys); err != nil {
			return err
		}
	}
	return nil
}

// detach implements registeredTable.
func (t *Table[K, E]) detach(
	ctx context.Context,
	tx Tx,
	k string,
	ops []detachOp,
) error {
	_, e, err := t.entry(ctx, tx, k)
	if err != nil {
		return err
	}
	for _, op := range ops {
		ref := t.references[op.ref]
		var call string
		switch {
		case op.drop:
			ref.dropTarget(e, op.target)
			call = "Drop"
		case ref.onDeletePolicy() == Inline:
			if err = ref.inlineTarget(ctx, tx, e, op.target); err != nil {
				return err
			}
			continue
		default:
			ref.detachTarget(e, op.target)
			call = "Detach"
		}
		// An earlier op can remove the target too, so this checks the link, not a
		// change.
		if slices.Contains(ref.targets(e), op.target) {
			return errors.Newf(
				"[gorp] - %s %s still holds %s %s through %s after its %s",
				t.name,
				k,
				op.target.Table,
				op.target.Key,
				ref.Name(),
				call,
			)
		}
	}
	// A detach moves the values of e, so it checks them.
	w := t.writer(tx, checkUnique)
	w.derived = true
	if err = w.Set(ctx, e); err != nil || t.onRewrite == nil {
		return err
	}
	return t.onRewrite(ctx, tx, e)
}

// delete deletes entries and applies the OnDelete of every reference that points at
// them, as applyOnDelete does.
func (t *Table[K, E]) delete(
	ctx context.Context,
	tx Tx,
	entries []E,
	planned *DeleteEffects,
	held HeldFunc[K, E],
) error {
	if t.registered &&
		t.db.registry.needsPlan(t.name, len(entries), t.db.MaxDeleteSize) {
		if err := t.applyOnDelete(ctx, tx, entries, planned, held); err != nil {
			return err
		}
	}
	w := t.writer(tx, 0)
	if err := w.deleteEntries(ctx, entries); err != nil || !t.idempotencyData {
		return err
	}
	keys := make([]K, len(entries))
	for i, e := range entries {
		keys[i] = e.GorpKey()
	}
	return t.Idempotency().ClearData(ctx, tx, keys)
}

// applyOnDelete applies the OnDelete of every reference that points at entries, from
// planned when it is not nil. Before it changes anything, it calls held, when not nil,
// with each entry that a Weak reference holds and those holders.
func (t *Table[K, E]) applyOnDelete(
	ctx context.Context,
	tx Tx,
	entries []E,
	planned *DeleteEffects,
	held HeldFunc[K, E],
) error {
	keys := make([]K, len(entries))
	for i, e := range entries {
		keys[i] = e.GorpKey()
	}
	var (
		plan *deletePlan
		err  error
	)
	weak := held != nil
	formatted := make([]string, len(keys))
	for i, k := range keys {
		formatted[i] = FormatKey(k)
	}
	if planned != nil && current(*planned, tx, t.db.registry, t.name, keys) {
		plan, err = t.db.registry.planned(tx, t.name, formatted, *planned, weak)
	} else {
		plan, err = t.db.registry.plan(
			ctx,
			tx,
			t.name,
			formatted,
			t.db.MaxDeleteSize,
			weak,
		)
	}
	if err != nil {
		return err
	}
	if len(plan.weak) > 0 {
		if err = t.callHeld(ctx, tx, entries, plan, held); err != nil {
			return err
		}
	}
	return t.db.registry.apply(ctx, tx, plan)
}

// callHeld calls held with each entry of the table that the delete of plan removes and
// that a Weak reference of an entry the delete keeps holds, and with those holders: the
// entries the caller asked to delete first, then, in key order, those that a cascade
// deletes.
func (t *Table[K, E]) callHeld(
	ctx context.Context,
	tx Tx,
	entries []E,
	plan *deletePlan,
	held HeldFunc[K, E],
) error {
	removed := func(d Dependent) bool { return plan.contains(d.Holder) }
	holders := func(text string) []Dependent {
		deps := plan.weak[text]
		if !slices.ContainsFunc(deps, removed) {
			return deps
		}
		return slices.DeleteFunc(slices.Clone(deps), removed)
	}
	requested := make(set.Set[string], len(entries))
	for _, e := range entries {
		text := FormatKey(e.GorpKey())
		requested.Add(text)
		if deps := holders(text); len(deps) > 0 {
			if err := held(ctx, tx, e, deps); err != nil {
				return err
			}
		}
	}
	var cascaded []K
	for text := range plan.weak {
		if requested.Contains(text) || len(holders(text)) == 0 {
			continue
		}
		k, err := key.Parse[K](text)
		if err != nil {
			return err
		}
		cascaded = append(cascaded, k)
	}
	if len(cascaded) == 0 {
		return nil
	}
	slices.SortFunc(cascaded, key.Order[K]())
	var more []E
	if err := t.NewRetrieve().
		Where(MatchKeys[K, E](cascaded...)).
		Entries(&more).
		Exec(ctx, tx); err != nil {
		return err
	}
	for _, e := range more {
		if err := held(ctx, tx, e, holders(FormatKey(e.GorpKey()))); err != nil {
			return err
		}
	}
	return nil
}

// referenceIndex implements registeredTable.
func (t *Table[K, E]) referenceIndex(name string) (int, bool) {
	i := slices.IndexFunc(t.references, func(r Reference[K, E]) bool {
		return r.Name() == name
	})
	return i, i >= 0
}

// watches implements registeredTable.
func (t *Table[K, E]) watches(table string) bool {
	_, ok := t.onTargetSet[table]
	return ok
}

// targetSet implements registeredTable.
func (t *Table[K, E]) targetSet(
	ctx context.Context,
	tx Tx,
	k string,
	table string,
) error {
	_, e, err := t.entry(ctx, tx, k)
	if errors.Is(err, query.ErrNotFound) {
		// The function of HoldTargetHooks deleted the entry after the set.
		return nil
	}
	if err != nil {
		return err
	}
	return t.onTargetSet[table](ctx, tx, e)
}

// Dependent is an entry that holds a reference to another entry.
type Dependent struct {
	// Holder is the entry that holds the reference.
	Holder Target
	// Reference is the name of the reference.
	Reference string
	// Kind is the kind of the link.
	Kind LinkKind
	// Tag is the Tag of the reference's config.
	Tag uint8
}

// Dependents returns the entries of every open table that hold a reference to the entry
// with key k, as seen by snap, once for each reference that holds it. A Weak reference
// holds k after k is deleted. It waits for each reference's index to populate, or for
// ctx to end, and fails if one failed to populate.
func (t *Table[K, E]) Dependents(
	ctx context.Context,
	snap Snapshot,
	k K,
) ([]Dependent, error) {
	deps, err := t.DependentsEach(ctx, snap, []K{k})
	if err != nil {
		return nil, err
	}
	return deps[0], nil
}

// Uses returns the entries of every open table that hold a Use reference to the entry
// with key k, as seen by snap, once each, even when an entry holds it through several
// references. It waits and fails as Dependents does.
func (t *Table[K, E]) Uses(ctx context.Context, snap Snapshot, k K) ([]Target, error) {
	deps, err := t.Dependents(ctx, snap, k)
	if err != nil {
		return nil, err
	}
	return usersIn(deps), nil
}

// Uses returns the entries that use target as seen by snap, as Table.Uses does, for a
// target whose table the caller does not hold. It returns none for a table that no
// reference points at.
func (db *DB) Uses(
	ctx context.Context,
	snap Snapshot,
	target Target,
) ([]Target, error) {
	deps, err := db.registry.dependents(ctx, snap, target.Table, []Target{target}, nil)
	if err != nil {
		return nil, err
	}
	return usersIn(deps[0]), nil
}

// usersIn returns the holder of each Use reference in deps, once each.
func usersIn(deps []Dependent) []Target {
	var (
		out  []Target
		seen = make(set.Set[Target], len(deps))
	)
	for _, d := range deps {
		if d.Kind == Use && !seen.Contains(d.Holder) {
			seen.Add(d.Holder)
			out = append(out, d.Holder)
		}
	}
	return out
}

// PlacedIn returns the records that hold a Place link to target, as seen by tx. It
// waits for each index as Table.Dependents does.
func PlacedIn(ctx context.Context, tx Tx, target Target) ([]Target, error) {
	var out []Target
	for _, ref := range txDB(tx).registry.referencesTo(target.Table) {
		if ref.linkKind() != Place {
			continue
		}
		keys, err := ref.dependentsOf(ctx, tx, target)
		if err != nil {
			return nil, err
		}
		for _, k := range keys {
			out = append(out, Target{Table: ref.referenceID().Table, Key: k})
		}
	}
	return out, nil
}

// LinksOf returns the links that the record target holds, as seen by tx. It returns an
// error wrapping query.ErrNotFound when the record does not exist.
func LinksOf(ctx context.Context, tx Tx, target Target) ([]Link, error) {
	t, err := txDB(tx).registry.table(target.Table)
	if err != nil {
		return nil, err
	}
	return t.links(ctx, tx, target.Key)
}

// FilterReferenced selects entries held through any listed tag, or those held through
// none of them when referenced is false. It counts staged links and commits in flight.
// A failed reference index fails the query without scanning the holder table.
func (t *Table[K, E]) FilterReferenced(
	referenced bool,
	tag uint8,
	tags ...uint8,
) Filter[K, E] {
	tags = append([]uint8{tag}, tags...)
	return Filter[K, E]{
		resolve: func(ctx context.Context, snap Snapshot, point *K) (resolved[K, E], error) {
			if point != nil {
				held, err := t.heldKey(ctx, snap, tags, *point)
				if err != nil || held == referenced {
					return resolved[K, E]{}, err
				}
				return resolved[K, E]{keys: keyset.Of([]K{})}, nil
			}
			held, err := t.heldKeys(ctx, snap, tags)
			if err != nil {
				return resolved[K, E]{}, err
			}
			codec := key.NewCodec[K](t.keyPrefix)
			return resolved[K, E]{
				raw: func(k, _ []byte) (bool, error) {
					return held.Contains(codec.Decode(k)) == referenced, nil
				},
			}, nil
		},
	}
}

func (t *Table[K, E]) heldKey(
	ctx context.Context,
	snap Snapshot,
	tags []uint8,
	k K,
) (bool, error) {
	target := NewTarget(t.name, k)
	held := false
	for _, ref := range t.db.registry.referencesTo(t.name) {
		if !slices.Contains(tags, ref.referenceTag()) {
			continue
		}
		// Each matching index must be valid, even after a hit.
		ok, err := ref.heldTarget(ctx, snap, target)
		if err != nil {
			return false, err
		}
		held = held || ok
	}
	return held, nil
}

func (t *Table[K, E]) heldKeys(
	ctx context.Context,
	snap Snapshot,
	tags []uint8,
) (set.Set[K], error) {
	held := make(set.Set[K])
	text := func(s string) {
		if k, err := key.Parse[K](s); err == nil && key.Format(k) == s {
			held.Add(k)
		}
	}
	for _, ref := range t.db.registry.referencesTo(t.name) {
		if !slices.Contains(tags, ref.referenceTag()) {
			continue
		}
		if err := ref.heldTargets(ctx, snap, t.name, held, text); err != nil {
			return nil, err
		}
	}
	return held, nil
}

// DependentsEach returns, at each position of keys, the dependents of the entry with
// that key, as Dependents does. It probes each reference once for all of keys.
func (t *Table[K, E]) DependentsEach(
	ctx context.Context,
	snap Snapshot,
	keys []K,
) ([][]Dependent, error) {
	targets := make([]Target, len(keys))
	for i, k := range keys {
		targets[i] = Target{Table: t.name, Key: FormatKey(k)}
	}
	return t.db.registry.dependents(ctx, snap, t.name, targets, keys)
}

// Targets returns each target that e holds through the references of the table, in the
// order of the references.
func (t *Table[K, E]) Targets(e E) []Target {
	targets := make([]Target, 0, len(t.references))
	for _, r := range t.references {
		targets = append(targets, r.targets(e)...)
	}
	return targets
}

// check validates the references e holds against tx. It reports whether every index
// already holds the targets of e for its entry, with the changes of tx applied. With
// relations false, it leaves the unique and acyclic checks to the caller.
func (t *Table[K, E]) check(
	ctx context.Context,
	tx Tx,
	e E,
	relations bool,
) (bool, error) {
	current := true
	for _, r := range t.references {
		refCurrent, err := r.check(ctx, tx, t, e, relations)
		if err != nil {
			return false, err
		}
		current = current && refCurrent
	}
	return current, nil
}

// entry returns the key that k encodes and the entry stored under it.
func (t *Table[K, E]) entry(
	ctx context.Context,
	snap Snapshot,
	k string,
) (K, E, error) {
	var (
		zeroK K
		zeroE E
		e     E
	)
	pk, err := key.Parse[K](k)
	if err != nil {
		return zeroK, zeroE, err
	}
	err = t.NewRetrieve().Where(MatchKeys[K, E](pk)).Entry(&e).Exec(ctx, snap)
	if err != nil {
		return zeroK, zeroE, err
	}
	return pk, e, nil
}

func parseKeys[K Key](keys []string) ([]K, error) {
	out := make([]K, len(keys))
	for i, k := range keys {
		pk, err := key.Parse[K](k)
		if err != nil {
			return nil, err
		}
		out[i] = pk
	}
	return out, nil
}
