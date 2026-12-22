// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Sibling is the name of a record or a group in the group with key Parent, or at the
// top when Parent is the zero key. A namespaced scope keeps each Sibling unique among
// its records and its groups.
type Sibling struct {
	Parent Key
	Name   string
}

// SiblingSpace returns the name of the unique space of the siblings of scope.
func SiblingSpace(scope resource.Type) string { return "namespace." + string(scope) }

// NewMemberIndex returns the index that keeps the name of each record of the namespaced
// scope unique among the records and the groups in its group. sibling returns the
// Sibling of a record. Names compare as stored, so each writer of a record, a migration
// through gorp.WrapWriter included, must store its name in one normal form.
func NewMemberIndex[K gorp.Key, E gorp.Entry[K]](
	scope resource.Type,
	sibling func(E) Sibling,
) *gorp.UniqueIndex[K, E, Sibling] {
	return gorp.NewUniqueIndex(
		"sibling",
		SiblingSpace(scope),
		func(e E) (Sibling, bool) { return sibling(e), true },
	)
}

// SiblingError returns err as a validation error that names the kind of the holder of
// the name when err is a clash of sibling names, and returns err unchanged otherwise.
// errors.As finds the gorp.UniqueError of the clash in the error.
func SiblingError(err error) error {
	var clash gorp.UniqueError
	if !errors.As(err, &clash) {
		return err
	}
	s, ok := clash.Value.(Sibling)
	if !ok {
		return err
	}
	where := " in the same group"
	if s.Parent == uuid.Nil() {
		where = ""
	}
	return validate.PathedError(validate.WithCause(
		err,
		"a %s named %s already exists%s",
		clash.Holder.Table,
		s.Name,
		where,
	), "name")
}

// siblingIndex is the index of the names of the groups of one namespaced scope.
type siblingIndex = *gorp.UniqueIndex[Key, *Group, Sibling]

// newSiblingIndexes returns the index of the names of the groups of each namespaced
// scope.
func newSiblingIndexes() map[resource.Type]siblingIndex {
	indexes := make(map[resource.Type]siblingIndex)
	for _, r := range memberRules {
		if r.namespaced {
			indexes[r.scope] = newSiblingIndex(r.scope)
		}
	}
	return indexes
}

// newSiblingIndex returns the index that keeps the names of the groups of the
// namespaced scope unique among siblings, compared as stored: the rule of the scope
// (ServiceConfig.NameRules) puts each name in its stored form. A group of that scope
// sits at the top or in a group, since only a pinned scope takes another parent. The
// index exempts a group whose parent is not a group, as it has no place among siblings.
func newSiblingIndex(scope resource.Type) siblingIndex {
	return gorp.NewUniqueIndex(
		"sibling_"+string(scope),
		SiblingSpace(scope),
		func(g *Group) (Sibling, bool) {
			if g.Scope != scope {
				return Sibling{}, false
			}
			return siblingOf(*g)
		},
	)
}

// siblingOf returns the place of g among the siblings of its scope, and false when the
// parent of g is not a group.
func siblingOf(g Group) (Sibling, bool) {
	s := Sibling{Name: g.Name}
	if g.Parent == nil {
		return s, true
	}
	if g.Parent.Type != resource.TypeGroup {
		return Sibling{}, false
	}
	parent, err := KeyFromResourceID(*g.Parent)
	if err != nil {
		// A raw write can store a malformed key. The group stays out of the index, so
		// the Core still opens over it.
		return Sibling{}, false
	}
	s.Parent = parent
	return s, true
}

// CheckRename returns the error that Writer.Rename of the group key to name returns for
// a name that the rule of its scope refuses, or a name that a member or a group beside
// the group holds, as seen by snap. It returns nil for a name whose holder allowed
// refuses, so that its answer names no record that the caller cannot see. A nil allowed
// accepts each record.
func (s *Service) CheckRename(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
	name string,
	allowed func(resource.ID) (bool, error),
) error {
	var g Group
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&g).
		Exec(ctx, snap); err != nil {
		return err
	}
	if name == g.Name {
		return nil
	}
	stored := g.Name
	g.Name = name
	if err := checkName(s.cfg.NameRules, &g); err != nil {
		return err
	}
	if g.Name == stored {
		return nil
	}
	index, ok := s.siblings[g.Scope]
	if !ok {
		return nil
	}
	place, ok := siblingOf(g)
	if !ok {
		return nil
	}
	holder, found, err := index.Holder(ctx, snap, place)
	if err != nil || !found {
		return err
	}
	return checkHolder(g.Scope, place, holder, allowed)
}

// CheckMove returns the error that Writer.SetParent of the groups keys to the group
// parent, or to the top for nil, returns for a name that a member or a group in parent
// holds, or that two of the groups share, as seen by snap. It passes over a name whose
// holder allowed refuses, as CheckRename does. A nil allowed accepts each record.
func (s *Service) CheckMove(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
	parent *Key,
	allowed func(resource.ID) (bool, error),
) error {
	var moving []Group
	if err := s.NewRetrieve().
		Where(MatchKeys(keys...)).
		Entries(&moving).
		Exec(ctx, snap); err != nil {
		return err
	}
	arrived := make(map[Sibling]gorp.Target, len(moving))
	for _, g := range moving {
		index, ok := s.siblings[g.Scope]
		if !ok {
			continue
		}
		g.Parent = nil
		if parent != nil {
			g.Parent = new(ResourceID(*parent))
		}
		place, ok := siblingOf(g)
		if !ok {
			continue
		}
		self := gorp.NewTarget(string(resource.TypeGroup), g.Key)
		holder, found := arrived[place]
		if !found {
			arrived[place] = self
			var err error
			if holder, found, err = index.Holder(ctx, snap, place); err != nil {
				return err
			}
		}
		if !found || holder == self {
			continue
		}
		if err := checkHolder(g.Scope, place, holder, allowed); err != nil {
			return err
		}
	}
	return nil
}

// checkHolder returns the error of a write of a group of scope to place, which holder
// holds, or nil when allowed refuses holder. A nil allowed accepts each record.
func checkHolder(
	scope resource.Type,
	place Sibling,
	holder gorp.Target,
	allowed func(resource.ID) (bool, error),
) error {
	if allowed != nil {
		id := resource.ID{Type: resource.Type(holder.Table), Key: holder.Key}
		if ok, err := allowed(id); err != nil || !ok {
			return err
		}
	}
	return SiblingError(gorp.UniqueError{
		Space:  SiblingSpace(scope),
		Holder: holder,
		Value:  place,
	})
}
