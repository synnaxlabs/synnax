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
	"fmt"
	"slices"
	"strings"

	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// CrossedLink is a link from an entry to an entry of another owner.
type CrossedLink struct {
	// Holder is the entry that holds the link.
	Holder Target
	// HolderOwner is the owner of Holder, or the zero Target when it has none.
	HolderOwner Target
	// Target is the entry that the link points at.
	Target Target
	// TargetOwner is the owner of Target.
	TargetOwner Target
	// Reference is the name of the reference that holds the link.
	Reference string
}

// String returns the link as a sentence with no period.
func (l CrossedLink) String() string {
	owned := "has no owner"
	if l.HolderOwner != (Target{}) {
		owned = fmt.Sprintf("belongs to %s %s", l.HolderOwner.Table, l.HolderOwner.Key)
	}
	return fmt.Sprintf(
		"%s %s %s and cannot reference %s %s of %s %s through %s",
		l.Holder.Table,
		l.Holder.Key,
		owned,
		l.Target.Table,
		l.Target.Key,
		l.TargetOwner.Table,
		l.TargetOwner.Key,
		l.Reference,
	)
}

// maxCrossedLinks is the most links that an OwnerError lists.
const maxCrossedLinks = 10

// OwnerError is the validation error of a write that would leave a link between two
// owners. See KeyReferenceConfig.Owner.
type OwnerError struct {
	// Links are the links in the way, at most ten.
	Links []CrossedLink
}

// Error implements error.
func (e OwnerError) Error() string {
	links := make([]string, len(e.Links))
	for i, l := range e.Links {
		links[i] = l.String()
	}
	return strings.Join(links, "; ") + ": " + validate.ErrValidation.Error()
}

// Unwrap returns validate.ErrValidation.
func (OwnerError) Unwrap() error { return validate.ErrValidation }

// crossed returns the link from holder, an entry of holderOwner, to target, an entry of
// targetOwner, and whether KeyReferenceConfig.Owner refuses it.
func crossed(
	holder, holderOwner, target, targetOwner Target,
	reference string,
) (CrossedLink, bool) {
	if targetOwner == (Target{}) || targetOwner == holderOwner {
		return CrossedLink{}, false
	}
	return CrossedLink{
		Holder:      holder,
		HolderOwner: holderOwner,
		Target:      target,
		TargetOwner: targetOwner,
		Reference:   reference,
	}, true
}

// ownerOf returns the owner of the entry that target names, as seen by tx: the last
// entry of the chain that starts at target and follows the Owner reference of each
// table. It returns the zero Target when an entry of the chain has no owner.
func (r *registry) ownerOf(
	ctx context.Context,
	tx Tx,
	target Target,
) (Target, error) {
	var owner Target
	for {
		table, err := r.table(target.Table)
		if err != nil || !table.owned() {
			return owner, err
		}
		if owner, err = table.heldOwner(ctx, tx, target.Key); err != nil {
			return Target{}, err
		}
		if owner == (Target{}) {
			return Target{}, nil
		}
		target = owner
	}
}

// owned implements registeredTable.
func (t *Table[K, E]) owned() bool { return t.owner != nil }

// linksAnyOwner implements registeredTable.
func (t *Table[K, E]) linksAnyOwner() bool { return t.anyOwner }

// heldOwner implements registeredTable.
func (t *Table[K, E]) heldOwner(ctx context.Context, tx Tx, k string) (Target, error) {
	pk, err := key.Parse[K](k)
	if err != nil {
		return Target{}, err
	}
	held, err := t.owner.heldBy(ctx, tx, pk)
	if err != nil || len(held) == 0 {
		return Target{}, err
	}
	return held[0], nil
}

// uses implements registeredTable.
func (t *Table[K, E]) uses(ctx context.Context, tx Tx, k string) ([]use, error) {
	if t.anyOwner {
		return nil, nil
	}
	pk, err := key.Parse[K](k)
	if err != nil {
		return nil, err
	}
	var uses []use
	for _, ref := range t.references {
		if ref.linkKind() != Use {
			continue
		}
		held, err := ref.heldBy(ctx, tx, pk)
		if err != nil {
			return nil, err
		}
		for _, target := range held {
			uses = append(uses, use{target: target, reference: ref.Name()})
		}
	}
	return uses, nil
}

// keysOf implements registeredTable.
func (t *Table[K, E]) keysOf(targets []Target) (any, error) {
	keys := make([]K, len(targets))
	for i, target := range targets {
		k, err := key.Parse[K](target.Key)
		if err != nil {
			return nil, err
		}
		keys[i] = k
	}
	return keys, nil
}

// ownerOf returns the owner of e as a write of e to tx leaves it.
func (t *Table[K, E]) ownerOf(ctx context.Context, tx Tx, e E) (Target, error) {
	if t.owner == nil {
		return Target{}, nil
	}
	held := t.owner.targets(e)
	if len(held) == 0 {
		return Target{}, nil
	}
	table, err := t.db.registry.table(held[0].Table)
	if err != nil {
		return Target{}, err
	}
	if !table.owned() {
		return held[0], nil
	}
	return t.db.registry.ownerOf(ctx, tx, held[0])
}

// CheckOwners returns an OwnerError when KeyReferenceConfig.Owner refuses a link from e
// to one of targets. It reads the owner of e from e, and the owner of each target from
// tx. Call it before a write of e, with the targets that the write adds, for links that
// no Reference of the table holds. reference names those links in the error. A target
// that is no key of an open table has no owner.
func (t *Table[K, E]) CheckOwners(
	ctx context.Context,
	tx Tx,
	e E,
	reference string,
	targets ...Target,
) error {
	state := tx.txIdentity()
	if len(targets) == 0 || t.anyOwner || (state != nil && state.migrating) {
		return nil
	}
	owner, err := t.ownerOf(ctx, tx, e)
	if err != nil {
		return err
	}
	var links []CrossedLink
	for _, target := range targets {
		table, ok := t.db.registry.openTable(target.Table)
		if !ok {
			continue
		}
		if target.Key, ok = table.normalize(target.Key); !ok {
			continue
		}
		targetOwner, err := t.db.registry.ownerOf(ctx, tx, target)
		if err != nil {
			return err
		}
		link, refused := crossed(
			NewTarget(t.name, e.GorpKey()), owner, target, targetOwner, reference,
		)
		if refused {
			links = append(links, link)
		}
	}
	if len(links) == 0 {
		return nil
	}
	return OwnerError{Links: links[:min(len(links), maxCrossedLinks)]}
}

// checkOwners returns an OwnerError when one of added, the targets that a write of e
// adds, belongs to another owner than e.
func (r *reference[K, E, T]) checkOwners(
	ctx context.Context,
	tx Tx,
	t *Table[K, E],
	e E,
	added []T,
) error {
	if len(added) == 0 {
		return nil
	}
	owner, err := t.ownerOf(ctx, tx, e)
	if err != nil {
		return err
	}
	for _, v := range added {
		target := r.format(v)
		targetOwner, err := t.db.registry.ownerOf(ctx, tx, target)
		if err != nil {
			return err
		}
		link, refused := crossed(
			NewTarget(t.name, e.GorpKey()), owner, target, targetOwner, r.name,
		)
		if refused {
			return r.atTarget(e, v, OwnerError{Links: []CrossedLink{link}})
		}
	}
	return nil
}

// changesOwner reports whether a write that gives the entry with key k the targets held
// changes the target that the entry holds in scope, which is stored. It is false for an
// entry that does not exist.
func (r *reference[K, E, T]) changesOwner(scope *txState, k K, stored, held []T) bool {
	if slices.Equal(stored, held) {
		return false
	}
	return len(stored) > 0 || r.store.Current(scope, k, nil)
}

// checkMoves returns an OwnerError when a link that a record of moved holds, or that
// points at one, crosses from one owner to another. A move gives each record that the
// moved one owns a new owner too, so it checks those as well.
func (r *registry) checkMoves(ctx context.Context, tx Tx, moved []Target) error {
	c := moveCheck{
		registry: r,
		tx:       tx,
		waiting:  make(map[string][]Target),
		passed:   make(set.Set[Target], len(moved)),
		owners:   make(map[Target]Target, len(moved)),
		found:    make(set.Set[CrossedLink]),
	}
	for _, record := range moved {
		c.enqueue(record)
	}
	for len(c.tables) > 0 && len(c.crossed) < maxCrossedLinks {
		table := c.tables[0]
		records := c.waiting[table]
		c.tables = c.tables[1:]
		delete(c.waiting, table)
		if err := c.check(ctx, table, records); err != nil {
			return err
		}
	}
	if len(c.crossed) == 0 {
		return nil
	}
	return OwnerError{Links: c.crossed[:min(len(c.crossed), maxCrossedLinks)]}
}

// moveCheck is the state of a checkMoves.
type moveCheck struct {
	registry *registry
	tx       Tx
	// waiting holds the records to check by table, and tables the names of those tables
	// in the order to check them.
	waiting map[string][]Target
	tables  []string
	// passed holds each record that waiting held.
	passed set.Set[Target]
	// owners holds the owner of each record that the check read.
	owners map[Target]Target
	// crossed holds each crossed link once, in the order that the check finds them.
	// found holds the same links.
	crossed []CrossedLink
	found   set.Set[CrossedLink]
}

func (c *moveCheck) enqueue(record Target) {
	if c.passed.Contains(record) {
		return
	}
	c.passed.Add(record)
	if _, ok := c.waiting[record.Table]; !ok {
		c.tables = append(c.tables, record.Table)
	}
	c.waiting[record.Table] = append(c.waiting[record.Table], record)
}

func (c *moveCheck) ownerOf(ctx context.Context, record Target) (Target, error) {
	if owner, ok := c.owners[record]; ok {
		return owner, nil
	}
	owner, err := c.registry.ownerOf(ctx, c.tx, record)
	if err != nil {
		return Target{}, err
	}
	c.owners[record] = owner
	return owner, nil
}

// compare adds the link from holder to target through reference when it crosses.
func (c *moveCheck) compare(
	ctx context.Context,
	holder, target Target,
	reference string,
) error {
	holderOwner, err := c.ownerOf(ctx, holder)
	if err != nil {
		return err
	}
	targetOwner, err := c.ownerOf(ctx, target)
	if err != nil {
		return err
	}
	link, refused := crossed(holder, holderOwner, target, targetOwner, reference)
	if refused && !c.found.Contains(link) {
		c.found.Add(link)
		c.crossed = append(c.crossed, link)
	}
	return nil
}

// check adds each crossed link that one of records holds and each that points at one,
// and enqueues the records that they own. records are of the table named name.
func (c *moveCheck) check(ctx context.Context, name string, records []Target) error {
	table, err := c.registry.table(name)
	if err != nil {
		return err
	}
	for _, record := range records {
		uses, err := table.uses(ctx, c.tx, record.Key)
		if err != nil {
			return err
		}
		for _, u := range uses {
			if err = c.compare(ctx, record, u.target, u.reference); err != nil {
				return err
			}
		}
	}
	keys, err := table.keysOf(records)
	if err != nil {
		return err
	}
	for _, ref := range c.registry.referencesTo(name) {
		if !ref.ownerReference() && ref.linkKind() != Use {
			continue
		}
		if err = c.checkHolders(ctx, ref, records, keys); err != nil {
			return err
		}
	}
	return nil
}

// checkHolders enqueues each record that holds one of records through ref when ref is
// an Owner reference, and otherwise adds the link of each when it crosses. keys are the
// keys of records.
func (c *moveCheck) checkHolders(
	ctx context.Context,
	ref registeredReference,
	records []Target,
	keys any,
) error {
	id := ref.referenceID()
	table, err := c.registry.table(id.Table)
	if err != nil || (table.linksAnyOwner() && !ref.ownerReference()) {
		return err
	}
	holders, err := ref.dependents(ctx, c.tx, records, keys)
	if err != nil {
		return err
	}
	for i, held := range holders {
		slices.Sort(held)
		for _, k := range held {
			holder := Target{Table: id.Table, Key: k}
			if ref.ownerReference() {
				c.enqueue(holder)
			} else if err = c.compare(ctx, holder, records[i], id.Name); err != nil {
				return err
			}
		}
	}
	return nil
}
