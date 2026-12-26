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
	"strings"

	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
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

// OwnerOf returns the owner of the entry that target names, as seen by tx: the last
// entry of the chain that starts at target and follows the Owner reference of each
// table. It returns the zero Target when an entry of the chain has no owner, and when
// no open table holds target.
func OwnerOf(ctx context.Context, tx Tx, target Target) (Target, error) {
	r := txDB(tx).registry
	if !r.holds(target.Table) {
		return Target{}, nil
	}
	return r.ownerOf(ctx, tx, target)
}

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
	links, known := t.owner.indexedLinks(nil, tx, pk)
	if !known {
		_, e, err := t.entry(ctx, tx, k)
		if errors.Is(err, query.ErrNotFound) {
			return Target{}, nil
		}
		if err != nil {
			return Target{}, err
		}
		links = t.owner.links(nil, e)
	}
	if len(links) == 0 {
		return Target{}, nil
	}
	return links[0].Target, nil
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

// moves reports whether a write of e to tx changes the entry that owns e directly. It
// is true while the index of the Owner reference has not loaded.
func (t *Table[K, E]) moves(tx Tx, e E) bool {
	if t.owner == nil {
		return false
	}
	stored, known := t.owner.indexedLinks(nil, tx, e.GorpKey())
	if !known {
		return true
	}
	next := t.owner.targets(e)
	if len(stored) == 0 || len(next) == 0 {
		return len(stored) != len(next)
	}
	return stored[0].Target != next[0]
}

// crossedLinks implements registeredTable.
func (t *Table[K, E]) crossedLinks(
	ctx context.Context,
	tx Tx,
	k string,
	owner Target,
) ([]CrossedLink, error) {
	if t.anyOwner {
		return nil, nil
	}
	pk, err := key.Parse[K](k)
	if err != nil {
		return nil, err
	}
	var (
		e       E
		read    bool
		crossed []CrossedLink
	)
	for _, ref := range t.references {
		if ref.linkKind() == Place {
			continue
		}
		links, known := ref.indexedLinks(nil, tx, pk)
		if !known {
			if !read {
				if _, e, err = t.entry(ctx, tx, k); errors.Is(err, query.ErrNotFound) {
					return nil, nil
				}
				if err != nil {
					return nil, err
				}
				read = true
			}
			links = ref.links(nil, e)
		}
		for _, link := range links {
			targetOwner, err := t.db.registry.ownerOf(ctx, tx, link.Target)
			if err != nil {
				return nil, err
			}
			if targetOwner == (Target{}) || targetOwner == owner {
				continue
			}
			crossed = append(crossed, CrossedLink{
				Holder:      Target{Table: t.name, Key: k},
				HolderOwner: owner,
				Target:      link.Target,
				TargetOwner: targetOwner,
				Reference:   ref.Name(),
			})
		}
	}
	return crossed, nil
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
	if len(added) == 0 || r.kind == Place || t.anyOwner {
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
		if targetOwner == (Target{}) || targetOwner == owner {
			continue
		}
		return r.atTarget(e, v, OwnerError{Links: []CrossedLink{{
			Holder:      NewTarget(t.name, e.GorpKey()),
			HolderOwner: owner,
			Target:      target,
			TargetOwner: targetOwner,
			Reference:   r.name,
		}}})
	}
	return nil
}

// checkMoves returns an OwnerError when a link that a record of moved holds, or that
// points at one, crosses from one owner to another. A move gives each record that the
// moved one owns a new owner too, so it checks those as well.
func (r *registry) checkMoves(ctx context.Context, tx Tx, moved []Target) error {
	c := moveCheck{
		registry: r,
		tx:       tx,
		passed:   make(set.Set[Target], len(moved)),
		found:    make(set.Set[CrossedLink]),
	}
	c.enqueue(moved...)
	for i := 0; i < len(c.queue) && len(c.crossed) < maxCrossedLinks; i++ {
		if err := c.check(ctx, c.queue[i]); err != nil {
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
	// queue holds each record to check once. passed holds the same records.
	queue  []Target
	passed set.Set[Target]
	// crossed holds each crossed link once, in the order that the check finds them.
	// found holds the same links.
	crossed []CrossedLink
	found   set.Set[CrossedLink]
}

func (c *moveCheck) enqueue(records ...Target) {
	for _, record := range records {
		if !c.passed.Contains(record) {
			c.passed.Add(record)
			c.queue = append(c.queue, record)
		}
	}
}

func (c *moveCheck) add(links ...CrossedLink) {
	for _, l := range links {
		if !c.found.Contains(l) {
			c.found.Add(l)
			c.crossed = append(c.crossed, l)
		}
	}
}

// check adds each crossed link that record holds and each that points at it, and
// enqueues the records that it owns.
func (c *moveCheck) check(ctx context.Context, record Target) error {
	owner, err := c.registry.ownerOf(ctx, c.tx, record)
	if err != nil {
		return err
	}
	table, err := c.registry.table(record.Table)
	if err != nil {
		return err
	}
	links, err := table.crossedLinks(ctx, c.tx, record.Key, owner)
	if err != nil {
		return err
	}
	c.add(links...)
	for _, ref := range c.registry.referencesTo(record.Table) {
		switch {
		case ref.ownerReference():
			err = c.enqueueOwned(ctx, ref, record)
		case ref.linkKind() == Use && owner != (Target{}):
			err = c.checkHolders(ctx, ref, record, owner)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// enqueueOwned enqueues each record that record owns through ref.
func (c *moveCheck) enqueueOwned(
	ctx context.Context,
	ref registeredReference,
	record Target,
) error {
	keys, err := ref.dependentsOf(ctx, c.tx, record)
	if err != nil {
		return err
	}
	for _, k := range keys {
		c.enqueue(Target{Table: ref.referenceID().Table, Key: k})
	}
	return nil
}

// checkHolders adds the link of each record that holds record through ref and does not
// belong to owner, the owner of record.
func (c *moveCheck) checkHolders(
	ctx context.Context,
	ref registeredReference,
	record, owner Target,
) error {
	id := ref.referenceID()
	table, err := c.registry.table(id.Table)
	if err != nil || table.linksAnyOwner() {
		return err
	}
	keys, err := ref.dependentsOf(ctx, c.tx, record)
	if err != nil {
		return err
	}
	for _, k := range keys {
		holder := Target{Table: id.Table, Key: k}
		holderOwner, err := c.registry.ownerOf(ctx, c.tx, holder)
		if err != nil {
			return err
		}
		if holderOwner != owner {
			c.add(CrossedLink{
				Holder:      holder,
				HolderOwner: holderOwner,
				Target:      record,
				TargetOwner: owner,
				Reference:   id.Name,
			})
		}
	}
	return nil
}
