// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package symbol

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// symbol.
func (CreatePayload) Handle(Symbol) (Symbol, error) {
	return Symbol{}, actions.CoreOnlyError("a symbol create")
}

// Handle applies the set to the symbol's name, data, group, or project.
func (p SetPayload) Handle(s Symbol) (Symbol, error) {
	return edit(s, patch.Set(p))
}

// Handle applies the remove to the symbol's name, data, group, or project.
func (p RemovePayload) Handle(s Symbol) (Symbol, error) {
	return edit(s, patch.Remove(p))
}

// Handle applies the insert to the symbol's name, data, group, or project.
func (p InsertPayload) Handle(s Symbol) (Symbol, error) {
	return edit(s, patch.Insert(p))
}

// Handle applies the move to the symbol's name, data, group, or project.
func (p MovePayload) Handle(s Symbol) (Symbol, error) {
	return edit(s, patch.Move(p))
}

// document is the part of a symbol that path actions edit.
type document struct {
	Handle  handle.Handle `json:"handle"`
	Name    string        `json:"name"`
	Data    Spec          `json:"data"`
	Group   *group.Key    `json:"group,omitzero"`
	Project *project.Key  `json:"project,omitzero"`
}

// edit applies a path action to a copy of the symbol's document. An action outside the
// document, such as a path to the symbol's key, is rejected.
func edit(s Symbol, a patch.Action) (Symbol, error) {
	d, err := patch.Edit(
		document{
			Handle:  s.Handle,
			Name:    s.Name,
			Data:    s.Data,
			Group:   s.Group,
			Project: s.Project,
		},
		a,
	)
	if err != nil {
		return Symbol{}, err
	}
	s.Handle, s.Name, s.Data = d.Handle, d.Name, d.Data
	s.Group, s.Project = d.Group, d.Project
	return s, nil
}

func newSetAction(s patch.Set) Action { return NewSetAction(SetPayload(s)) }

func newRemoveAction(r patch.Remove) Action { return NewRemoveAction(RemovePayload(r)) }
