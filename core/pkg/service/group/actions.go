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
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// group.
func (CreatePayload) Handle(Group) (Group, error) {
	return Group{}, actions.CoreOnlyError("a group create")
}

// Handle applies the set to the group's name.
func (p SetPayload) Handle(g Group) (Group, error) {
	return edit(g, patch.Set(p))
}

// Handle applies the remove to the group's name.
func (p RemovePayload) Handle(g Group) (Group, error) {
	return edit(g, patch.Remove(p))
}

// Handle applies the insert to the group's name.
func (p InsertPayload) Handle(g Group) (Group, error) {
	return edit(g, patch.Insert(p))
}

// Handle applies the move to the group's name.
func (p MovePayload) Handle(g Group) (Group, error) {
	return edit(g, patch.Move(p))
}

// Handle sets the group's parent. Writer.Apply checks the move and moves the records in
// the group.
func (p SetParentPayload) Handle(g Group) (Group, error) {
	g.Parent = p.Parent
	return g, nil
}

// document is the part of a group that path actions edit.
type document struct {
	Handle handle.Handle `json:"handle"`
	Name   string        `json:"name"`
}

// edit applies a path action to a copy of the group's document. An action outside the
// document, such as a path to the group's parent, is rejected.
func edit(g Group, a patch.Action) (Group, error) {
	d, err := patch.Edit(document{Handle: g.Handle, Name: g.Name}, a)
	if err != nil {
		return Group{}, err
	}
	g.Handle, g.Name = d.Handle, d.Name
	return g, nil
}
