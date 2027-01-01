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
	"maps"
	"slices"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Sibling is the place of a record or a group: its name or its handle in the group with
// key Parent, or at the top of a tree when Parent is the zero key. A scope has one
// global tree and one for each project, and the device scope has one for each rack. A
// name at the top of the global tree is at the top of no project. A namespaced scope
// keeps the Sibling of each handle unique among its records and its groups, and its
// names can repeat. Any other scope keeps the Sibling of each name and of each handle
// unique among its groups, and NewNameIndex keeps it unique among the records of one
// space.
type Sibling struct {
	// Project is the project whose tree has Name at its top, and the zero key in a
	// group and at the top of any other tree.
	Project uuid.UUID
	// Rack is the key of the rack whose tree has Name at its top, and empty in a group
	// and at the top of any other tree.
	Rack   string
	Parent Key
	Name   string
}

// Unowned implements gorp.Owned. The owner of a Sibling is its project.
func (s Sibling) Unowned() (Sibling, bool) {
	owned := s.Project != uuid.Nil()
	s.Project = uuid.Nil()
	return s, owned
}

// FoldHandle returns s, whose Name is a handle, with the handle in the form that
// handle.Fold gives. The indexes of handles compare this form.
func (s Sibling) FoldHandle() Sibling {
	s.Name = handle.Fold(s.Name)
	return s
}

// siblingSpace returns the name of the space of the names of the groups of scope.
func siblingSpace(scope resource.Type) string { return "namespace." + string(scope) }

// NewMemberIndex returns the index that keeps the handle of each record of the
// namespaced scope unique among the handles of the records and the groups in its group.
// sibling returns the place of a record with its handle as the Name.
func NewMemberIndex[K gorp.Key, E gorp.Entry[K]](
	scope resource.Type,
	sibling func(E) Sibling,
) *gorp.UniqueIndex[K, E, Sibling] {
	return gorp.NewFoldedUniqueIndex(
		"sibling",
		handleSpacePrefix+handleSpace(scope),
		func(e E) (Sibling, bool) { return sibling(e), true },
		Sibling.FoldHandle,
	)
}

// SiblingError returns err as a validation error that names the kind of the holder of
// the name, and its tier when the clash is between a project and Global, when err is a
// clash of sibling names. It returns err unchanged otherwise. errors.As finds the
// gorp.UniqueError of the clash in the error, whose Held is the Sibling of the holder,
// with its project.
func SiblingError(err error) error {
	var clash gorp.UniqueError
	if !errors.As(err, &clash) {
		return err
	}
	s, ok := clash.Value.(Sibling)
	if !ok {
		return err
	}
	field := "name"
	if isHandleSpace(clash.Space) {
		field = "handle"
	}
	return validate.PathedError(
		siblingText(err, clash, s, clashPlace(clash, s)),
		field,
	)
}

// clashPlace returns the words for where the holder of clash, the clash of s, is.
func clashPlace(clash gorp.UniqueError, s Sibling) string {
	held, _ := clash.Held.(Sibling)
	switch {
	case s.Parent != uuid.Nil():
		return " in the same group"
	case s.Rack != "":
		return " in the same rack"
	case s.Project == uuid.Nil() && held.Project != uuid.Nil():
		return " in a project"
	case s.Project != uuid.Nil() && held.Project == uuid.Nil():
		return " in Global"
	}
	return ""
}

// siblingText returns the validation error of cause, the clash of s, whose holder is at
// where.
func siblingText(cause error, clash gorp.UniqueError, s Sibling, where string) error {
	return validate.WithCause(cause, "%s", clashText(clash, s, where))
}

// clashText returns the text of clash, the clash of s, whose holder is at where.
func clashText(clash gorp.UniqueError, s Sibling, where string) string {
	what := " named "
	if isHandleSpace(clash.Space) {
		what = " with the handle "
		// The handle of the holder can have another case.
		if held, ok := clash.Held.(Sibling); ok {
			s.Name = held.Name
		}
	}
	return holderKind(clash) + what + s.Name + " already exists" + where
}

// NameProject returns err, an error of SiblingError for a global name that a project
// holds, with the name of the project in its text. name returns that name, or false to
// leave the text as it is. NameProject returns any other error unchanged, and calls
// name for none.
func NameProject(err error, name func(project uuid.UUID) (string, bool)) error {
	var (
		clash gorp.UniqueError
		path  validate.PathError
	)
	if !errors.As(err, &clash) || !errors.As(err, &path) {
		return err
	}
	s, ok := clash.Value.(Sibling)
	held, _ := clash.Held.(Sibling)
	if !ok || s.Project != uuid.Nil() || held.Project == uuid.Nil() {
		return err
	}
	project, ok := name(held.Project)
	if !ok {
		return err
	}
	// With err as the cause, an errors.Codec sends the path error in it in place of the
	// new text.
	path.Err = siblingText(path.Err, clash, s, " in the project "+project)
	return path
}

// vowelTypes holds the types whose words take "an".
var vowelTypes = set.New(
	resource.TypeEnumeration,
	resource.TypeEtherCATMaster,
	resource.TypeEtherCATSlave,
	resource.TypeHTTPServer,
	resource.TypeICD,
	resource.TypeMqttBroker,
	resource.TypeNIChassis,
	resource.TypeNIDevice,
	resource.TypeOPCUAServer,
	resource.TypeRTSPCamera,
)

// holderKind returns the words for the holder of the clashing name or handle, with
// their article. A group of named colors is a palette.
func holderKind(clash gorp.UniqueError) string {
	t := resource.Type(clash.Holder.Table)
	isPalette := clash.Space == siblingSpace(resource.TypeColor) ||
		clash.Space == handleSpacePrefix+handleSpace(resource.TypeColor)
	if t == resource.TypeGroup && isPalette {
		return "a palette"
	}
	return kindOf(t)
}

// kindOf returns the words for a record of type t, with their article.
func kindOf(t resource.Type) string {
	if vowelTypes.Contains(t) {
		return "an " + resource.Noun(t)
	}
	return "a " + resource.Noun(t)
}

// siblingIndex is the index of the names of the groups of one scope.
type siblingIndex = *gorp.UniqueIndex[Key, *Group, Sibling]

// newSiblingIndexes returns the index of the names of the groups of each scope that
// holds a record type and is not namespaced.
func newSiblingIndexes() map[resource.Type]siblingIndex {
	indexes := make(map[resource.Type]siblingIndex)
	for _, r := range memberRules {
		if _, ok := indexes[r.scope]; !ok && !r.namespaced {
			indexes[r.scope] = newSiblingIndex(r.scope)
		}
	}
	return indexes
}

// handleSpace returns the name of the space of the handles of the groups of scope. The
// records of a namespaced scope share it.
func handleSpace(scope resource.Type) string { return "group." + string(scope) }

// newHandleIndexes returns the index of the handles of the groups of each scope that
// holds a record type.
func newHandleIndexes() map[resource.Type]siblingIndex {
	indexes := make(map[resource.Type]siblingIndex)
	for _, r := range memberRules {
		if _, ok := indexes[r.scope]; !ok {
			indexes[r.scope] = NewHandleIndex(
				handleSpace(r.scope),
				handleInScope(r.scope),
			)
		}
	}
	return indexes
}

// handleInScope returns a function that returns the place of the handle of a group of
// scope, and false for any other group and for one with no place.
func handleInScope(scope resource.Type) func(*Group) (Sibling, bool) {
	inScope := siblingInScope(scope)
	return func(g *Group) (Sibling, bool) {
		s, ok := inScope(g)
		s.Name = g.Handle
		return s, ok
	}
}

// handled returns the table of the groups of scope with the rule that keeps their
// handles unique.
func (s *Service) handled(scope resource.Type) HandledTable[Key, *Group] {
	index, indexed := s.handles[scope]
	inScope := handleInScope(scope)
	return HandledTable[Key, *Group]{
		Type:  tableName,
		Table: s.table,
		Index: index,
		SiblingOf: func(g *Group) (Sibling, bool) {
			if !indexed {
				return Sibling{}, false
			}
			return inScope(g)
		},
		NameOf:    func(g *Group) string { return g.Name },
		SetHandle: func(g *Group, h handle.Handle) { g.Handle = h },
	}
}

// FillHandles gives each stored group with no handle one from its name.
func (s *Service) FillHandles(ctx context.Context, tx gorp.Tx) error {
	for _, scope := range slices.Sorted(maps.Keys(s.handles)) {
		if err := s.handled(scope).Fill(ctx, tx, func(g *Group) bool {
			return slices.Contains(s.cfg.Builtins, g.Key)
		}); err != nil {
			return err
		}
	}
	return nil
}

// newSiblingIndex returns the index that keeps the names of the groups of scope unique
// among siblings. A group sits at the top of the global tree, of a project, or of a
// rack, or in a group. The index exempts a group with any other parent, as it has no
// place among siblings.
func newSiblingIndex(scope resource.Type) siblingIndex {
	return gorp.NewOwnedUniqueIndex(
		"sibling_"+string(scope),
		siblingSpace(scope),
		siblingInScope(scope),
	)
}

// siblingInScope returns a function that returns the place of a group of scope among
// its siblings, and false for any other group and for one with no place.
func siblingInScope(scope resource.Type) func(*Group) (Sibling, bool) {
	return func(g *Group) (Sibling, bool) {
		if g.Scope != scope {
			return Sibling{}, false
		}
		return siblingOf(*g)
	}
}

// siblingOf returns the place of g among the siblings of its scope, and false when the
// parent of g is no group, project, or rack. A raw write can store a malformed parent
// key. That group has no place either, so the Core still opens over it.
func siblingOf(g Group) (Sibling, bool) {
	s := Sibling{Name: g.Name}
	if g.Parent == nil {
		return s, true
	}
	var err error
	if g.Parent.Type == resource.TypeGroup {
		s.Parent, err = KeyFromResourceID(*g.Parent)
		return s, err == nil
	}
	if g.Parent.Type == resource.TypeProject {
		s.Project, err = uuid.Parse(g.Parent.Key)
		return s, err == nil
	}
	s.Rack = g.Parent.Key
	return s, g.Parent.Type == resource.TypeRack
}

// named returns the table of the groups of scope. A scope with no index has no unique
// names.
func (s *Service) named(scope resource.Type) NamedTable[Key, *Group] {
	index, indexed := s.siblings[scope]
	return NamedTable[Key, *Group]{
		Type:  tableName,
		Table: s.table,
		Index: index,
		SiblingOf: func(g *Group) (Sibling, bool) {
			if !indexed {
				return Sibling{}, false
			}
			return siblingInScope(scope)(g)
		},
		SetName: func(g *Group, name string) { g.Name = name },
	}
}

// NumberDuplicateNames gives a free name to each stored group whose name another group
// holds at its place, as NamedTable.NumberDuplicates does, and returns the renames. It
// passes over the groups of a namespaced scope, whose names can repeat.
func (s *Service) NumberDuplicateNames(
	ctx context.Context,
	tx gorp.Tx,
) ([]Rename, error) {
	var renames []Rename
	for _, scope := range slices.Sorted(maps.Keys(s.siblings)) {
		renamed, err := s.named(scope).NumberDuplicates(ctx, tx, s.cfg.Builtins...)
		if err != nil {
			return nil, err
		}
		renames = append(renames, renamed...)
	}
	return renames, nil
}

// CheckHandle returns the error that Writer.ChangeHandle of the group key to next
// returns for a handle that breaks the format, or one that a member or a group beside
// the group holds, as seen by snap. It returns nil for a handle whose holder allowed
// refuses, so that its answer names no record that the caller cannot see. A nil allowed
// accepts each record.
func (s *Service) CheckHandle(
	ctx context.Context,
	snap gorp.Snapshot,
	key Key,
	next handle.Handle,
	allowed func(resource.ID) (bool, error),
) error {
	var g Group
	if err := s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&g).
		Exec(ctx, snap); err != nil {
		return err
	}
	if next == g.Handle {
		return nil
	}
	changed := g
	changed.Handle = next
	if err := s.handled(g.Scope).checkChange(&g, &changed); err != nil {
		return err
	}
	if err := changed.Validate(); err != nil {
		return err
	}
	return SiblingError(s.CheckArrivals(ctx, snap, ArrivalsOf(changed), nil, allowed))
}

// CheckMove returns the error that Writer.SetParent of the groups keys to the group
// parent, or for nil to the TopParent of each, returns for a name that a member or a
// group there holds, or that two of the groups share, as seen by snap. It passes over a
// name whose holder allowed refuses, as CheckHandle does. A nil allowed accepts each
// record.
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
	for i := range moving {
		if parent != nil {
			moving[i].Parent = new(ResourceID(*parent))
			continue
		}
		var err error
		if moving[i].Parent, err = topParent(ctx, snap, moving[i]); err != nil {
			return err
		}
	}
	return SiblingError(
		s.CheckArrivals(ctx, snap, ArrivalsOf(moving...), nil, allowed),
	)
}
