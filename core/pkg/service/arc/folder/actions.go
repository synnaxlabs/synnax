// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package folder

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// folder.
func (CreatePayload) Handle(Folder) (Folder, error) {
	return Folder{}, actions.CoreOnlyError("a folder create")
}

// Handle applies the set to the folder's name, handle, parent, or project.
func (p SetPayload) Handle(d Folder) (Folder, error) {
	return edit(d, patch.Set(p))
}

// Handle applies the remove to the folder's name, handle, parent, or project.
func (p RemovePayload) Handle(d Folder) (Folder, error) {
	return edit(d, patch.Remove(p))
}

// Handle applies the insert to the folder's name, handle, parent, or project.
func (p InsertPayload) Handle(d Folder) (Folder, error) {
	return edit(d, patch.Insert(p))
}

// Handle applies the move to the folder's name, handle, parent, or project.
func (p MovePayload) Handle(d Folder) (Folder, error) {
	return edit(d, patch.Move(p))
}

// document is the part of a folder that path actions edit.
type document struct {
	Name    string       `json:"name"`
	Handle  string       `json:"handle"`
	Parent  *Key         `json:"parent,omitzero"`
	Project *project.Key `json:"project,omitzero"`
}

// edit applies a path action to a copy of the folder's document. An action outside
// the document, such as a path to the folder's key, is rejected.
func edit(d Folder, a patch.Action) (Folder, error) {
	doc, err := patch.Edit(
		document{
			Name: d.Name, Handle: d.Handle, Parent: d.Parent, Project: d.Project,
		},
		a,
	)
	if err != nil {
		return Folder{}, err
	}
	d.Name, d.Handle = doc.Name, doc.Handle
	d.Parent, d.Project = doc.Parent, doc.Project
	return d, nil
}
