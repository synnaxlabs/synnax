// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package project

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// Follow returns the project of a record that holder holds, such as an NI device in a
// chassis, after a write changes the project of the record from prev to next. Pass a
// nil prev for a new record. A holder in a project keeps each record it holds in that
// project, so Follow returns the holder's project when the write leaves the project as
// it was. With a Core-wide holder, it returns next. It returns a validation error on
// the project field when the write moves the record to a project that is not its
// holder's.
func Follow(
	ctx context.Context,
	tx gorp.Tx,
	holder resource.ID,
	prev, next *Key,
) (*Key, error) {
	held, err := holderProject(ctx, tx, holder)
	if err != nil {
		return nil, err
	}
	if held == nil {
		return next, nil
	}
	if lo.FromPtr(next) != lo.FromPtr(prev) && lo.FromPtr(next) != *held {
		return nil, validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"must be the project of %s %s, which holds it",
			holder.Type,
			holder.Key,
		), "project")
	}
	return held, nil
}

// holderProject returns the project that holder is placed in. It returns nil when
// holder is Core-wide, or when it does not exist, since the store refuses a record with
// a missing holder and names the field.
func holderProject(
	ctx context.Context,
	tx gorp.Tx,
	holder resource.ID,
) (*Key, error) {
	links, err := gorp.LinksOf(
		ctx, tx, gorp.Target{Table: string(holder.Type), Key: holder.Key},
	)
	if err != nil {
		return nil, errors.Skip(err, query.ErrNotFound)
	}
	l, ok := lo.Find(links, func(l gorp.Link) bool {
		return l.Kind == gorp.Place && l.Target.Table == string(resource.TypeProject)
	})
	if !ok {
		return nil, nil
	}
	k, err := KeyFromResourceID(
		resource.ID{Type: resource.TypeProject, Key: l.Target.Key},
	)
	if err != nil {
		return nil, err
	}
	return &k, nil
}

// GroupProject returns the project that a record of type t in the group with key
// belongs to: the parent at the top of the group's chain. It returns nil for a nil key
// and for a Core-wide group, and a validation error on the group field when the group
// cannot hold t.
func GroupProject(
	ctx context.Context,
	snap gorp.Snapshot,
	key *group.Key,
	t resource.Type,
) (*Key, error) {
	if key == nil {
		return nil, nil
	}
	if err := group.CheckMember(ctx, snap, key, t, nil); err != nil {
		return nil, err
	}
	top, err := group.TopParent(ctx, snap, *key)
	if err != nil {
		return nil, validate.PathedError(err, "group")
	}
	return TopParentProject(top, t)
}

// ValidateGroup returns a validation error on the group field when g is not in project
// p, or is in a project when p is nil, for a global record. A nil g is valid.
func ValidateGroup(
	ctx context.Context,
	tx gorp.Tx,
	p *Key,
	g *group.Key,
	t resource.Type,
) error {
	proj, err := GroupProject(ctx, tx, g, t)
	if err != nil || g == nil || lo.FromPtr(proj) == lo.FromPtr(p) {
		return err
	}
	if p == nil {
		return validate.PathedError(errors.Wrapf(
			validate.ErrValidation, "group %s is in a project", *g,
		), "group")
	}
	return validate.PathedError(errors.Wrapf(
		validate.ErrValidation,
		"group %s is not in project %s",
		*g,
		*p,
	), "group")
}

// ViewOwner returns the project of a view or a panel that an import under parent
// writes. It is parent, or nil, for a global record, when parent is zero and the file
// is of a tree. It returns a validation error on the parent field for a parent that is
// not a project, and for a file of no tree with no parent.
func ViewOwner(parent resource.ID, tree bool) (*Key, error) {
	if tree && parent.IsZero() {
		return nil, nil
	}
	p, err := KeyFromResourceID(parent)
	if err != nil {
		return nil, validate.PathedError(err, "parent")
	}
	return &p, nil
}

// SharedOwner returns the project of a shared item, such as a named color, that an
// import under parent writes. It is parent for a file of a tree, and nil, for a global
// item, when parent is zero or the file is not of a tree. A parent that is not a
// project is a validation error on the parent field.
func SharedOwner(parent resource.ID, tree bool) (*Key, error) {
	if !tree {
		return nil, nil
	}
	return ViewOwner(parent, true)
}

// Placement is the group and project of a record.
type Placement struct {
	// Group is the group that holds the record, or nil.
	Group *group.Key
	// Project is the project that holds the record, or nil when it is Core-wide.
	Project *Key
}

// Place returns the placement of a record of type t after an edit moves it from prev to
// next, and the actions that the move adds to the edit, built with set and remove. A
// new group moves the record into the project that holds the group, which adds a set of
// the project when it changes, or a remove when the group is Core-wide. A new project
// with the same group moves the record out of its group, which adds a remove of the
// group. Place returns a validation error on the group field when the new group cannot
// hold t.
func Place[A any](
	ctx context.Context,
	snap gorp.Snapshot,
	t resource.Type,
	prev, next Placement,
	set func(patch.Set) A,
	remove func(patch.Remove) A,
) (Placement, []A, error) {
	if !groupsEqual(prev.Group, next.Group) {
		p, err := GroupProject(ctx, snap, next.Group, t)
		if err != nil {
			return Placement{}, nil, err
		}
		if next.Group == nil || lo.FromPtr(next.Project) == lo.FromPtr(p) {
			return next, nil, nil
		}
		next.Project = p
		if p == nil {
			return next, []A{remove(patch.Remove{Key: "project"})}, nil
		}
		return next, []A{set(patch.Set{Path: []string{"project"}, Value: *p})}, nil
	}
	if next.Group == nil || lo.FromPtr(prev.Project) == lo.FromPtr(next.Project) {
		return next, nil, nil
	}
	next.Group = nil
	return next, []A{remove(patch.Remove{Key: "group"})}, nil
}

func groupsEqual(a, b *group.Key) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// TopParentProject returns the project that a record of type t belongs to when it sits
// in a group whose top parent is top. It returns nil when top is nil and a group of t
// can be global. It returns a validation error on the group field when top is not a
// project, or when top is nil and a group of t must sit under a project.
func TopParentProject(top *resource.ID, t resource.Type) (*Key, error) {
	if top == nil && group.Tiered(t) {
		return nil, nil
	}
	if top == nil || top.Type != resource.TypeProject {
		return nil, validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"a %s sits only in a group under a project",
			t,
		), "group")
	}
	k, err := KeyFromResourceID(*top)
	if err != nil {
		return nil, err
	}
	return &k, nil
}

// Move moves the entries of table with keys that are not in p into p, through tx, and
// returns the keys of the entries it moved. field returns the project field of an
// entry.
func Move[K gorp.Key, E gorp.Entry[K]](
	ctx context.Context,
	tx gorp.Tx,
	table *gorp.Table[K, E],
	p Key,
	keys []K,
	field func(e E) **Key,
) ([]K, error) {
	var moved []K
	err := table.NewUpdate().
		Where(gorp.And(
			gorp.MatchKeys[K, E](keys...),
			gorp.Match(func(_ gorp.Context, e E) (bool, error) {
				return *field(e) == nil || **field(e) != p, nil
			}),
		)).
		Change(func(_ gorp.Context, e E) E {
			moved = append(moved, e.GorpKey())
			*field(e) = &p
			return e
		}).
		Exec(ctx, tx)
	return moved, err
}
