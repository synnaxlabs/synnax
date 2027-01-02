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
	"maps"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// registeredTable is the part of a Table that references in other tables reach.
type registeredTable interface {
	// canonical reports whether k is a key of the table in the text form that
	// FormatKey returns.
	canonical(k string) bool
	// exists reports whether the entry with the text key k exists in snap.
	exists(ctx context.Context, snap Snapshot, k string) (bool, error)
	// issues reports whether the table has a TableConfig.Issued.
	issues() bool
	// issued reports whether the table issued the text key k.
	issued(k string) (bool, error)
	// deleteKeys deletes the entries with the text keys keys as a cascade.
	deleteKeys(ctx context.Context, tx Tx, keys []string) error
	// referenceIndex returns the index of the reference named name among the references
	// of the table, and false when the table has none of that name.
	referenceIndex(name string) (int, bool)
	// release stages, in tx, the removal of the unique values of the entries with the
	// text keys keys.
	release(tx Tx, keys []string) error
	// detach removes, drops, or inlines the targets of ops in the entry with the text
	// key k and writes it back as a detach.
	detach(ctx context.Context, tx Tx, k string, ops []detachOp) error
	// retarget moves the entry with the text key k from each target that moves holds
	// to the target it maps to, through the references at refs, and writes it back with
	// a checked write. from is the first moved target that the entry holds.
	retarget(
		ctx context.Context,
		tx Tx,
		k string,
		refs []int,
		from Target,
		moves map[Target]Target,
	) error
	// checkRelations runs the unique and acyclic checks of the references at refs
	// on the entry with the text key k.
	checkRelations(ctx context.Context, tx Tx, k string, refs []int) error
	// watches reports whether the table runs a hook when an entry of the table named
	// table that its entries hold is set.
	watches(table string) bool
	// targetSet runs the hook of the table for a set of an entry of the table named
	// table, with the entry of the text key k.
	targetSet(ctx context.Context, tx Tx, k, table string) error
	linkedTable
}

// linkedTable is the part of a registeredTable that reads the owner and the links of
// its entries.
type linkedTable interface {
	// normalize returns the key that k names in the text form that FormatKey returns,
	// and false when k names no key of the table.
	normalize(k string) (string, bool)
	// owned reports whether the table has an Owner reference.
	owned() bool
	// linksAnyOwner reports TableConfig.LinksAnyOwner.
	linksAnyOwner() bool
	// heldOwner returns the target that the entry with the text key k holds through the
	// Owner reference of the table, or the zero Target when it holds none or tx has no
	// such entry. It waits for the index of the reference to load.
	heldOwner(ctx context.Context, tx Tx, k string) (Target, error)
	// uses returns the targets that the entry with the text key k holds through the Use
	// references of the table, or nil when the table links any owner. It waits for the
	// indexes of the references to load.
	uses(ctx context.Context, tx Tx, k string) ([]use, error)
	// keysOf returns the keys of targets, entries of the table, as the keys that
	// registeredReference.dependents takes.
	keysOf(targets []Target) (any, error)
	// links returns the links that the entry with the text key k holds in snap.
	links(ctx context.Context, snap Snapshot, k string) ([]Link, error)
}

// use is a target that an entry holds through the Use reference named reference.
type use struct {
	target    Target
	reference string
}

// registeredReference is the part of a Reference that the delete walk reaches.
type registeredReference interface {
	referenceID() ReferenceID
	index() int
	onDeletePolicy() OnDelete
	canDetach() bool
	canDrop() bool
	canRetarget() bool
	linkKind() LinkKind
	referenceTag() uint8
	// ownerReference reports KeyReferenceConfig.Owner.
	ownerReference() bool
	targetTables() []string
	holderIndex
}

// holderIndex is the part of a registeredReference that finds the entries that hold a
// target.
type holderIndex interface {
	// dependents returns, at each position of targets, the text keys of the entries
	// that hold that target, or nil when no entry holds any of targets. keys is nil or
	// a slice of the keys of targets, which a reference whose values have that type
	// reads instead of parsing targets.
	dependents(
		ctx context.Context,
		snap Snapshot,
		targets []Target,
		keys any,
	) ([][]string, error)
	// dependentsOf returns the sorted text keys of the entries that hold target, from
	// the committed index and the changes of snap, so a delete meets them in a fixed
	// order. A transaction holds the DB lock, so it sees no commit in flight.
	dependentsOf(ctx context.Context, snap Snapshot, target Target) ([]string, error)
	heldTarget(ctx context.Context, snap Snapshot, target Target) (bool, error)
	// heldTargets adds the indexed keys of table to a set of that table's key type.
	// A reference to a target of another key type passes its text key to addText.
	heldTargets(
		ctx context.Context,
		snap Snapshot,
		table string,
		held any,
		addText func(string),
	) error
}

// detachOp removes or inlines target in the reference at index ref of an entry, or
// drops the part of the entry that holds it when drop is true.
type detachOp struct {
	ref    int
	target Target
	drop   bool
}

// registry holds the tables of a DB that take part in references, by name, the open
// tables that have indexes, by key prefix, and a count of open tables, by type name.
type registry struct {
	// version counts the changes to the registered tables and their references.
	version atomic.Uint64
	// mu guards every field below it.
	mu sync.RWMutex
	// open counts the open tables of each type name, registered or not.
	open   map[string]int
	tables map[string]registeredTable
	// names maps a key prefix to the name of the registered table that stores under it.
	names map[string]string
	// referencing maps a table name to the references that may point at it.
	referencing map[string][]registeredReference
	// indexed maps a key prefix to the open tables with indexes that store under it.
	indexed map[string][]any
	// spaces maps the name of a space of unique indexes to its *uniqueSpace.
	spaces map[string]any
	// watches caches the watchPlan of each table name. A change to tables or
	// referencing clears it.
	watches map[string]watchPlan
}

func newRegistry() *registry {
	return &registry{
		open:        make(map[string]int),
		tables:      make(map[string]registeredTable),
		names:       make(map[string]string),
		referencing: make(map[string][]registeredReference),
		indexed:     make(map[string][]any),
		spaces:      make(map[string]any),
		watches:     make(map[string]watchPlan),
	}
}

// reserve counts an open table whose entry type is named typeName. It fails when the
// type name of another open table starts typeName, or the other way around: the shorter
// name would then find the entries of both. Tables of one type name share their
// entries.
func (r *registry) reserve(typeName string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, other := range slices.Sorted(maps.Keys(r.open)) {
		if other != typeName && overlaps(other, typeName) {
			return errors.Newf(
				"[gorp] - table %q cannot open with table %q: the name of one starts "+
					"the name of the other, so one would read the entries of both",
				typeName,
				other,
			)
		}
	}
	r.open[typeName]++
	return nil
}

// free undoes reserve.
func (r *registry) free(typeName string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.open[typeName]--; r.open[typeName] == 0 {
		delete(r.open, typeName)
	}
}

// addIndexed adds table, which stores under prefix, to the tables that writers keep
// the indexes of.
func (r *registry) addIndexed(prefix []byte, table any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.indexed[string(prefix)] = append(r.indexed[string(prefix)], table)
}

// removeIndexed undoes addIndexed.
func (r *registry) removeIndexed(prefix []byte, table any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	kept := slices.DeleteFunc(
		slices.Clone(r.indexed[string(prefix)]),
		func(t any) bool { return t == table },
	)
	if len(kept) == 0 {
		delete(r.indexed, string(prefix))
		return
	}
	r.indexed[string(prefix)] = kept
}

// indexedTables returns the open tables with indexes that store under prefix.
func (r *registry) indexedTables(prefix []byte) []any {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.indexed[string(prefix)])
}

// register adds table, named name, which stores under prefix. Two registered tables
// cannot share a name or a prefix, and a table that a Weak reference points at must
// have a TableConfig.Issued.
func (r *registry) register(name string, prefix []byte, table registeredTable) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.version.Add(1)
	if _, ok := r.tables[name]; ok {
		return errors.Newf("[gorp] - table %q is already open", name)
	}
	if other, ok := r.names[string(prefix)]; ok {
		return errors.Newf(
			"[gorp] - table %q stores under the key prefix of open table %q",
			name,
			other,
		)
	}
	for _, ref := range r.referencing[name] {
		if err := checkIssues(ref, name, table); err != nil {
			return err
		}
	}
	r.tables[name] = table
	r.names[string(prefix)] = name
	clear(r.watches)
	return nil
}

// referenced returns the names of the tables that a reference may point at, in
// ascending order.
func (r *registry) referenced() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Sorted(maps.Keys(r.referencing))
}

// tableName returns the name of the registered table that stores under prefix.
func (r *registry) tableName(prefix []byte) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	name, ok := r.names[string(prefix)]
	return name, ok
}

// addReferences adds refs to the references that deletes of their target tables
// follow. It fails, adding none, when a Weak reference points at an open table with no
// TableConfig.Issued, or when an Owner reference closes a loop of owners.
func (r *registry) addReferences(refs []registeredReference) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.version.Add(1)
	for _, ref := range refs {
		for _, target := range ref.targetTables() {
			if t, ok := r.tables[target]; ok {
				if err := checkIssues(ref, target, t); err != nil {
					return err
				}
			}
		}
	}
	if err := r.checkOwnerLoops(refs); err != nil {
		return err
	}
	for _, ref := range refs {
		for _, target := range ref.targetTables() {
			r.referencing[target] = append(r.referencing[target], ref)
		}
	}
	clear(r.watches)
	return nil
}

// checkOwnerLoops fails when an Owner reference of refs, with the Owner references
// that r holds, makes a chain of owners that returns to the table of that reference.
// The owner of an entry in such a loop has no end. The caller holds the lock of r.
func (r *registry) checkOwnerLoops(refs []registeredReference) error {
	owners := make(map[string][]string)
	addOwner := func(ref registeredReference) {
		if ref.ownerReference() {
			holder := ref.referenceID().Table
			owners[holder] = append(owners[holder], ref.targetTables()...)
		}
	}
	for _, held := range r.referencing {
		for _, ref := range held {
			addOwner(ref)
		}
	}
	for _, ref := range refs {
		addOwner(ref)
	}
	for _, ref := range refs {
		if !ref.ownerReference() {
			continue
		}
		id := ref.referenceID()
		for _, target := range ref.targetTables() {
			if reachesOwner(owners, target, id.Table) {
				return errors.Newf(
					"[gorp] - owner reference %s of table %q closes a loop of owners "+
						"through table %q",
					id.Name,
					id.Table,
					target,
				)
			}
		}
	}
	return nil
}

// reachesOwner reports whether the chain of owners from the table from, through the
// owner tables of each table that owners gives, reaches the table to.
func reachesOwner(owners map[string][]string, from, to string) bool {
	reached := make(set.Set[string])
	for next := []string{from}; len(next) > 0; {
		table := next[len(next)-1]
		next = next[:len(next)-1]
		if table == to {
			return true
		}
		if !reached.Contains(table) {
			reached.Add(table)
			next = append(next, owners[table]...)
		}
	}
	return false
}

// checkIssues fails when ref is Weak and its target table, named name, has no
// TableConfig.Issued.
func checkIssues(ref registeredReference, name string, table registeredTable) error {
	if ref.onDeletePolicy() != Weak || table.issues() {
		return nil
	}
	id := ref.referenceID()
	return errors.Newf(
		"[gorp] - weak reference %s of table %q points at table %q, which has no Issued",
		id.Name,
		id.Table,
		name,
	)
}

// unregister removes the table named name and its references from r, and calls leave
// with the lock of r held.
func (r *registry) unregister(name string, prefix []byte, leave func(*registry)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.version.Add(1)
	leave(r)
	clear(r.watches)
	delete(r.tables, name)
	delete(r.names, string(prefix))
	for target, refs := range r.referencing {
		kept := refs[:0]
		for _, ref := range refs {
			if ref.referenceID().Table != name {
				kept = append(kept, ref)
			}
		}
		if len(kept) == 0 {
			delete(r.referencing, target)
			continue
		}
		r.referencing[target] = kept
	}
}

func (r *registry) table(name string) (registeredTable, error) {
	t, ok := r.openTable(name)
	if !ok {
		return nil, errors.Newf("[gorp] - no open table is named %q", name)
	}
	return t, nil
}

// openTable returns the open table named name, and false when no open table has it.
func (r *registry) openTable(name string) (registeredTable, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tables[name]
	return t, ok
}

// referencesTo returns the references that may point at the table named table.
func (r *registry) referencesTo(table string) []registeredReference {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.referencing[table])
}

// dependents returns, at each position of targets, the entries that hold that target
// through any registered reference. Every target is an entry of the table named table,
// and keys is a slice of their keys, in order.
func (r *registry) dependents(
	ctx context.Context,
	snap Snapshot,
	table string,
	targets []Target,
	keys any,
) ([][]Dependent, error) {
	type found struct {
		ref     registeredReference
		holders [][]string
	}
	var (
		all    []found
		counts = make([]int, len(targets))
	)
	for _, ref := range r.referencesTo(table) {
		holders, err := ref.dependents(ctx, snap, targets, keys)
		if err != nil {
			return nil, err
		}
		if holders == nil {
			continue
		}
		all = append(all, found{ref: ref, holders: holders})
		for i, held := range holders {
			counts[i] += len(held)
		}
	}
	out := make([][]Dependent, len(targets))
	for i, n := range counts {
		if n > 0 {
			out[i] = make([]Dependent, 0, n)
		}
	}
	for _, f := range all {
		id := f.ref.referenceID()
		for i, held := range f.holders {
			for _, k := range held {
				out[i] = append(out[i], Dependent{
					Holder:    Target{Table: id.Table, Key: k},
					Reference: id.Name,
					Kind:      f.ref.linkKind(),
					Tag:       f.ref.referenceTag(),
				})
			}
		}
	}
	return out, nil
}

// watchPlan is the part of a write's walk to the entries that watch it that depends
// only on the tables and their references.
type watchPlan struct {
	// refs maps the name of a table to the references to it that lie on a chain from
	// the written table to a table that watches it.
	refs map[string][]registeredReference
	// watching maps the name of each table that watches the written table to the table.
	watching map[string]registeredTable
}

// watchPlan returns the watchPlan of a write to the table named table. Its refs are nil
// when no table that watches it has a Use reference on a chain from it.
func (r *registry) watchPlan(table string) watchPlan {
	r.mu.RLock()
	p, ok := r.watches[table]
	r.mu.RUnlock()
	if ok {
		return p
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok = r.watches[table]; !ok {
		p = r.planWatch(table)
		r.watches[table] = p
	}
	return p
}

// planWatch builds the watchPlan of a write to the table named table. The caller holds
// the lock of r.
func (r *registry) planWatch(table string) watchPlan {
	type edge struct {
		target string
		ref    registeredReference
	}
	var edges []edge
	reached := set.Set[string]{table: {}}
	// users holds the tables with a Use reference to a reached table.
	users := make(set.Set[string])
	for frontier := []string{table}; len(frontier) > 0; {
		var next []string
		for _, target := range frontier {
			for _, ref := range r.referencing[target] {
				edges = append(edges, edge{target: target, ref: ref})
				owner := ref.referenceID().Table
				if ref.linkKind() == Use {
					users.Add(owner)
				}
				if !reached.Contains(owner) {
					reached.Add(owner)
					next = append(next, owner)
				}
			}
		}
		frontier = next
	}
	watching := make(map[string]registeredTable)
	for t := range users {
		if rt, ok := r.tables[t]; ok && rt.watches(table) {
			watching[t] = rt
		}
	}
	if len(watching) == 0 {
		return watchPlan{}
	}
	useful := set.New(slices.Collect(maps.Keys(watching))...)
	for grew := true; grew; {
		grew = false
		for _, e := range edges {
			if useful.Contains(e.ref.referenceID().Table) &&
				!useful.Contains(e.target) {
				useful.Add(e.target)
				grew = true
			}
		}
	}
	refs := make(map[string][]registeredReference)
	for _, e := range edges {
		if useful.Contains(e.ref.referenceID().Table) {
			refs[e.target] = append(refs[e.target], e.ref)
		}
	}
	return watchPlan{refs: refs, watching: watching}
}

// targetSet runs the target hook of each entry that uses target, or that uses an entry
// with a chain of references of any kind to target, when the table of the entry watches
// the table of target. p is the watchPlan of the table of target. targetSet runs the
// hooks of the entries that hold target directly first, then those one link further,
// and the hook of each entry once.
func (r *registry) targetSet(
	ctx context.Context,
	tx Tx,
	p watchPlan,
	target Target,
) error {
	var (
		seen = set.Set[Target]{target: {}}
		// hooked holds the entries that got their hook. A walk can reach an entry
		// through a Place reference first and a Use reference later.
		hooked = set.Set[Target]{target: {}}
	)
	for frontier := []Target{target}; len(frontier) > 0; {
		var holders, users []Target
		for _, t := range frontier {
			for _, ref := range p.refs[t.Table] {
				keys, err := ref.dependentsOf(ctx, tx, t)
				if err != nil {
					return err
				}
				_, watched := p.watching[ref.referenceID().Table]
				watched = watched && ref.linkKind() == Use
				for _, k := range keys {
					h := Target{Table: ref.referenceID().Table, Key: k}
					if !seen.Contains(h) {
						seen.Add(h)
						holders = append(holders, h)
					}
					if watched && !hooked.Contains(h) {
						hooked.Add(h)
						users = append(users, h)
					}
				}
			}
		}
		if err := p.runHooks(ctx, tx, users, target.Table); err != nil {
			return err
		}
		frontier = holders
	}
	return nil
}

// runHooks runs the target hook of each of users for a set of an entry of table, or
// leaves it to HoldTargetHooks.
func (p watchPlan) runHooks(
	ctx context.Context,
	tx Tx,
	users []Target,
	table string,
) error {
	held := tx.txIdentity().held
	for _, u := range users {
		if held != nil {
			held.add(heldHook{table: p.watching[u.Table], key: u.Key, target: table})
			continue
		}
		if err := p.watching[u.Table].targetSet(ctx, tx, u.Key, table); err != nil {
			return err
		}
	}
	return nil
}

// deletePlan is the full effect of deleting a set of entries.
type deletePlan struct {
	// table is the name of the table of the entries the caller asked to delete.
	table string
	// requested holds the text keys of the entries the caller asked to delete.
	requested set.Set[string]
	// cascades holds the text keys of the other entries to delete, by table name.
	cascades map[string]set.Set[string]
	// detaches holds the targets to remove, drop, or inline in each entry the delete
	// keeps. An entry leaves detaches when the plan adds it to cascades.
	detaches map[Target][]detachOp
	// size is the number of entries the plan deletes.
	size int
	// heldWanted is true when the delete asks for the Weak holders of its entries.
	heldWanted bool
	// weak holds, by text key, the Weak holders of each entry of table when heldWanted
	// is true. It is nil until the first such holder.
	weak map[string][]Dependent
}

// holdWeakly records that dep holds t through a Weak reference, when the delete asks
// for Weak holders and t is in table.
func (p *deletePlan) holdWeakly(t Target, dep Dependent) {
	if !p.heldWanted || t.Table != p.table {
		return
	}
	if p.weak == nil {
		p.weak = make(map[string][]Dependent)
	}
	p.weak[t.Key] = append(p.weak[t.Key], dep)
}

// changes returns the number of entries the plan deletes or rewrites.
func (p *deletePlan) changes() int { return p.size + len(p.detaches) }

// isRequested reports whether the caller asked to delete t.
func (p *deletePlan) isRequested(t Target) bool {
	return t.Table == p.table && p.requested.Contains(t.Key)
}

func (p *deletePlan) contains(t Target) bool {
	if p.isRequested(t) {
		return true
	}
	keys, ok := p.cascades[t.Table]
	return ok && keys.Contains(t.Key)
}

// request adds the entry with the text key k to the entries the caller asked to delete.
// It reports false when the plan already deletes the entry.
func (p *deletePlan) request(k string) bool {
	if p.requested.Contains(k) {
		return false
	}
	p.requested.Add(k)
	p.size++
	return true
}

// cascade adds t to the entries that a cascade deletes. It reports false when the plan
// already deletes t.
func (p *deletePlan) cascade(t Target) bool {
	if p.contains(t) {
		return false
	}
	keys, ok := p.cascades[t.Table]
	if !ok {
		keys = set.New[string]()
		p.cascades[t.Table] = keys
	}
	keys.Add(t.Key)
	p.size++
	delete(p.detaches, t)
	return true
}

// plan returns the effect of deleting the entries with the text keys keys from the
// table named table. It walks the references that point at each deleted entry: Cascade
// adds the referencing entry to the delete, Restrict fails unless the delete removes
// the referencing entry too, and Detach and Inline remove or replace the target in a
// referencing entry the delete keeps. plan reads only; it changes nothing. It fails
// when the delete would delete or rewrite more than limit entries.
func (r *registry) plan(
	ctx context.Context,
	tx Tx,
	table string,
	keys []string,
	limit int,
	weak bool,
) (*deletePlan, error) {
	w := newPlanWalk(table, keys, limit)
	w.plan.heldWanted = weak
	if err := r.walk(ctx, tx, w); err != nil {
		return nil, err
	}
	if err := w.checkRestrictions(); err != nil {
		return nil, err
	}
	return w.plan, nil
}

// needsPlan reports whether a delete of count entries from the table named table needs
// plan. When it returns false, plan returns a plan with no effects.
func (r *registry) needsPlan(table string, count, limit int) bool {
	if count > limit {
		return true
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.referencing[table]) > 0
}

// walk visits, breadth-first, each entry that holds an entry the delete of w removes,
// as seen by snap.
func (r *registry) walk(ctx context.Context, snap Snapshot, w *planWalk) error {
	if w.plan.changes() > w.limit {
		return w.tooLarge()
	}
	for len(w.queue) > 0 {
		target := w.queue[0]
		w.queue = w.queue[1:]
		for _, ref := range r.referencesTo(target.Table) {
			deps, err := ref.dependentsOf(ctx, snap, target)
			if err != nil {
				return err
			}
			for _, k := range deps {
				dep := Target{Table: ref.referenceID().Table, Key: k}
				if err := w.visit(ref, dep, target); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// planned returns the plan that effects describe, for a delete of the entries with the
// text keys keys from the table named table that PlanDelete planned in tx and that is
// still current. It fails with the RestrictError of a holder in effects.Restricts that
// tx has not deleted since, and on a detach or a drop through a reference that its
// holder's table does not have.
func (r *registry) planned(
	tx Tx,
	table string,
	keys []string,
	effects DeleteEffects,
	weak bool,
) (*deletePlan, error) {
	// The plan saw each Restrict holder in tx, so a holder that tx has not deleted
	// since still exists.
	for _, e := range effects.Restricts {
		if !deletedIn(tx, e.Holder) {
			return nil, RestrictError{
				Target:    e.Target,
				Holder:    e.Holder,
				Reference: e.Reference,
			}
		}
	}
	p := newDeletePlan(table)
	p.heldWanted = weak
	for _, k := range keys {
		p.request(k)
	}
	for _, e := range effects.Cascades {
		p.cascade(e.Holder)
	}
	for _, e := range effects.Weak {
		if deletedIn(tx, e.Holder) {
			continue
		}
		p.holdWeakly(e.Target, e.Dependent)
	}
	rewrite := func(rewrites []DeleteEffect, drop bool) error {
		for _, e := range rewrites {
			if deletedIn(tx, e.Holder) {
				continue
			}
			holder, err := r.table(e.Holder.Table)
			if err != nil {
				return err
			}
			i, ok := holder.referenceIndex(e.Reference)
			if !ok {
				return errors.Newf(
					"[gorp] - table %s has no reference %s",
					e.Holder.Table,
					e.Reference,
				)
			}
			p.detaches[e.Holder] = append(
				p.detaches[e.Holder],
				detachOp{ref: i, target: e.Target, drop: drop},
			)
		}
		return nil
	}
	if err := rewrite(effects.Detaches, false); err != nil {
		return nil, err
	}
	if err := rewrite(effects.Drops, true); err != nil {
		return nil, err
	}
	return p, nil
}

// restriction is a Restrict reference through which dependent holds target.
type restriction struct {
	ref       registeredReference
	dependent Target
	target    Target
}

func (rs restriction) err() error {
	return RestrictError{
		Target:    rs.target,
		Holder:    rs.dependent,
		Reference: rs.ref.referenceID().Name,
	}
}

// planWalk is the state of a breadth-first walk that builds a deletePlan.
type planWalk struct {
	plan         *deletePlan
	keys         []string
	limit        int
	queue        []Target
	restrictions []restriction
	// restricted holds each dependent of restrictions.
	restricted set.Set[Target]
	// effects holds, by OnDelete, the effect of the walk on each entry it meets, for
	// PlanDelete. It is nil for a delete.
	effects *[Weak + 1][]DeleteEffect
}

// record adds the effect of the delete of target on dep, which holds it through ref,
// when the walk is for PlanDelete.
func (w *planWalk) record(ref registeredReference, dep, target Target) {
	if w.effects != nil {
		p := ref.onDeletePolicy()
		if p == Inline {
			p = Detach
		}
		w.effects[p] = append(w.effects[p], newDeleteEffect(ref, dep, target))
	}
}

func newDeletePlan(table string) *deletePlan {
	return &deletePlan{
		table:     table,
		requested: set.New[string](),
		cascades:  make(map[string]set.Set[string]),
		detaches:  make(map[Target][]detachOp),
	}
}

func newPlanWalk(table string, keys []string, limit int) *planWalk {
	w := &planWalk{
		plan:       newDeletePlan(table),
		keys:       keys,
		limit:      limit,
		restricted: set.New[Target](),
	}
	for _, k := range keys {
		if w.plan.request(k) {
			w.queue = append(w.queue, Target{Table: table, Key: k})
		}
	}
	return w
}

// named returns the entries that the caller asked to delete, in words.
func (w *planWalk) named() string {
	if len(w.keys) > 1 {
		return strconv.Itoa(len(w.keys)) + " entries of " + w.plan.table
	}
	return w.plan.table + " " + w.keys[0]
}

func (w *planWalk) tooLarge() error {
	return errors.Wrapf(
		validate.ErrValidation,
		"deleting %s would change more than %d entries",
		w.named(),
		w.limit,
	)
}

func (w *planWalk) tooManyRestricts() error {
	return errors.Wrapf(
		validate.ErrValidation,
		"more than %d entries refuse deleting %s",
		w.limit,
		w.named(),
	)
}

// visit applies the delete policy of ref to dep, an entry that holds target through
// ref.
func (w *planWalk) visit(ref registeredReference, dep, target Target) error {
	switch ref.onDeletePolicy() {
	case Cascade:
		if !w.plan.isRequested(dep) {
			w.record(ref, dep, target)
		}
		if !w.plan.cascade(dep) {
			return nil
		}
		w.queue = append(w.queue, dep)
	case Restrict:
		if w.plan.contains(dep) {
			return nil
		}
		w.restrictions = append(
			w.restrictions,
			restriction{ref: ref, dependent: dep, target: target},
		)
		w.restricted.Add(dep)
		// The closure holds at most limit entries, so at least one restricted
		// dependent stays outside it.
		if len(w.restricted) > w.limit {
			if err := w.checkRestrictions(); err != nil {
				if w.effects != nil {
					return w.tooManyRestricts()
				}
				return err
			}
		}
	case Weak:
		w.record(ref, dep, target)
		w.plan.holdWeakly(target, newDeleteEffect(ref, dep, target).Dependent)
		return nil
	case Detach, Inline:
		if w.plan.contains(dep) {
			return nil
		}
		w.plan.detaches[dep] = append(
			w.plan.detaches[dep],
			detachOp{ref: ref.index(), target: target},
		)
		w.record(ref, dep, target)
	default:
		return errors.Newf("invalid delete policy %d", ref.onDeletePolicy())
	}
	if w.plan.changes() > w.limit {
		return w.tooLarge()
	}
	return nil
}

// checkRestrictions returns a RestrictError for the first restricted dependent that
// the plan does not delete.
func (w *planWalk) checkRestrictions() error {
	for _, rs := range w.restrictions {
		if !w.plan.contains(rs.dependent) {
			return rs.err()
		}
	}
	return nil
}

// apply carries out what p adds to the delete that the caller asked for: it detaches
// first, then cascades, so each Inline reads a target that still exists. It leaves the
// entries the caller asked to delete in place. Before the detaches, it releases the
// unique values of every entry that p deletes, so a detached entry can take one.
func (r *registry) apply(ctx context.Context, tx Tx, p *deletePlan) error {
	if len(p.detaches) > 0 {
		if err := r.release(tx, p); err != nil {
			return err
		}
	}
	for dep, ops := range p.detaches {
		t, err := r.table(dep.Table)
		if err != nil {
			return err
		}
		if err = t.detach(ctx, tx, dep.Key, ops); err != nil {
			return err
		}
	}
	for name, keys := range p.cascades {
		t, err := r.table(name)
		if err != nil {
			return err
		}
		if err := t.deleteKeys(ctx, tx, keys.Slice()); err != nil {
			return err
		}
	}
	return nil
}

// release stages, in tx, the removal of the unique values of every entry that p
// deletes.
func (r *registry) release(tx Tx, p *deletePlan) error {
	if err := r.releaseKeys(tx, p.table, p.requested); err != nil {
		return err
	}
	for name, keys := range p.cascades {
		if err := r.releaseKeys(tx, name, keys); err != nil {
			return err
		}
	}
	return nil
}

func (r *registry) releaseKeys(tx Tx, table string, keys set.Set[string]) error {
	t, err := r.table(table)
	if err != nil {
		return err
	}
	return t.release(tx, keys.Slice())
}
