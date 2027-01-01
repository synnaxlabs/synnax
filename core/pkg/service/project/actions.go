// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package project

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// project.
func (CreatePayload) Handle(Project) (Project, error) {
	return Project{}, actions.CoreOnlyError("a project create")
}

// Handle applies the set to the project's name.
func (p SetPayload) Handle(proj Project) (Project, error) {
	return edit(proj, patch.Set(p))
}

// Handle applies the remove to the project's name.
func (p RemovePayload) Handle(proj Project) (Project, error) {
	return edit(proj, patch.Remove(p))
}

// Handle applies the insert to the project's name.
func (p InsertPayload) Handle(proj Project) (Project, error) {
	return edit(proj, patch.Insert(p))
}

// Handle applies the move to the project's name.
func (p MovePayload) Handle(proj Project) (Project, error) {
	return edit(proj, patch.Move(p))
}

// document is the part of a project that path actions edit.
type document struct {
	Handle handle.Handle `json:"handle"`
	Name   string        `json:"name"`
}

// edit applies a path action to a copy of the project's document. An action outside the
// document, such as a path to the project's key, is rejected.
func edit(p Project, a patch.Action) (Project, error) {
	d, err := patch.Edit(document{Handle: p.Handle, Name: p.Name}, a)
	if err != nil {
		return Project{}, err
	}
	p.Handle, p.Name = d.Handle, d.Name
	return p, nil
}
