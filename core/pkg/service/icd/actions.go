// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates an
// ICD.
func (CreatePayload) Handle(ICD) (ICD, error) {
	return ICD{}, actions.CoreOnlyError("an ICD create")
}

// Handle applies the set to the ICD's name, messages, framing, or project.
func (p SetPayload) Handle(ic ICD) (ICD, error) {
	return edit(ic, patch.Set(p))
}

// Handle applies the remove to the ICD's name, messages, framing, or project.
func (p RemovePayload) Handle(ic ICD) (ICD, error) {
	return edit(ic, patch.Remove(p))
}

// Handle applies the insert to the ICD's name, messages, framing, or project.
func (p InsertPayload) Handle(ic ICD) (ICD, error) {
	return edit(ic, patch.Insert(p))
}

// Handle applies the move to the ICD's name, messages, framing, or project.
func (p MovePayload) Handle(ic ICD) (ICD, error) {
	return edit(ic, patch.Move(p))
}

// document is the part of an ICD that path actions edit.
type document struct {
	Handle   handle.Handle `json:"handle"`
	Name     string        `json:"name"`
	Messages []Message     `json:"messages"`
	Framing  *Framing      `json:"framing,omitzero"`
	Project  *project.Key  `json:"project,omitzero"`
}

// edit applies a path action to a copy of the ICD's document. An action outside the
// document, such as a path to the ICD's key, is rejected.
func edit(ic ICD, a patch.Action) (ICD, error) {
	d, err := patch.Edit(
		document{
			Handle:   ic.Handle,
			Name:     ic.Name,
			Messages: ic.Messages,
			Framing:  ic.Framing,
			Project:  ic.Project,
		},
		a,
	)
	if err != nil {
		return ICD{}, err
	}
	ic.Handle, ic.Name, ic.Messages = d.Handle, d.Name, d.Messages
	ic.Framing, ic.Project = d.Framing, d.Project
	return ic, nil
}
