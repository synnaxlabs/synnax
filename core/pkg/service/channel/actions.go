// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"slices"

	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// channel.
func (CreatePayload) Handle(Channel) (Channel, error) {
	return Channel{}, actions.CoreOnlyError("a channel create")
}

// Handle applies the set to the channel's group, project, description, or data type.
func (p SetPayload) Handle(c Channel) (Channel, error) {
	return edit(c, patch.Set(p))
}

// Handle applies the remove to the channel's group, project, description, or data type.
func (p RemovePayload) Handle(c Channel) (Channel, error) {
	return edit(c, patch.Remove(p))
}

// Handle applies the insert to the channel's group, project, description, or data type.
func (p InsertPayload) Handle(c Channel) (Channel, error) {
	return edit(c, patch.Insert(p))
}

// Handle applies the move to the channel's group, project, description, or data type.
func (p MovePayload) Handle(c Channel) (Channel, error) {
	return edit(c, patch.Move(p))
}

// Handle gives the channel the name of p.
func (p RenamePayload) Handle(c Channel) (Channel, error) {
	c.Name = p.Name
	return c, nil
}

// Handle gives new samples of the channel the unit of p, or none. It returns an error
// wrapping validate.ErrValidation when the channel has another unit.
func (p SetUnitPayload) Handle(c Channel) (Channel, error) {
	has, text := c.UnitText(), normalizeUnit(p.Unit)
	if has != "" && text != "" && has != text {
		return Channel{}, validate.PathedError(
			validate.Errorf("channel %q already has the unit %q", c.Name, has),
			"unit",
		)
	}
	return setUnit(c, p.Unit)
}

// Handle corrects the text of the unit of the channel that p names.
func (p LabelUnitPayload) Handle(c Channel) (Channel, error) {
	return LabelUnit(c, p.Key, p.Unit)
}

// document is the part of a channel that path actions edit.
type document struct {
	Group       *group.Key     `json:"group,omitzero"`
	Project     *project.Key   `json:"project,omitzero"`
	Description string         `json:"description"`
	DataType    telem.DataType `json:"data_type"`
}

// edit applies a path action to a copy of the channel's document. An action outside the
// document, such as a path to the channel's name, is rejected.
func edit(c Channel, a patch.Action) (Channel, error) {
	d, err := patch.Edit(
		document{
			Group:       c.Group,
			Project:     c.Project,
			Description: c.Description,
			DataType:    c.DataType,
		},
		a,
	)
	if err != nil {
		return Channel{}, err
	}
	c.Group, c.Project = d.Group, d.Project
	c.Description, c.DataType = d.Description, d.DataType
	return c, nil
}

func newSetAction(s patch.Set) Action { return NewSetAction(SetPayload(s)) }

// normalizeActions returns acts with each name in NFC and each unit as normalizeUnit
// gives it, so the Core stores and broadcasts one form.
func normalizeActions(acts []Action) []Action {
	out := slices.Clone(acts)
	for i, a := range out {
		switch {
		case a.Rename != nil:
			out[i] = NewRenameAction(RenamePayload{Name: normalizeName(a.Rename.Name)})
		case a.SetUnit != nil:
			out[i] = NewSetUnitAction(
				SetUnitPayload{Unit: normalizeUnit(a.SetUnit.Unit)},
			)
		case a.LabelUnit != nil:
			out[i] = NewLabelUnitAction(LabelUnitPayload{
				Key:  a.LabelUnit.Key,
				Unit: normalizeUnit(a.LabelUnit.Unit),
			})
		}
	}
	return out
}

func newRemoveAction(r patch.Remove) Action { return NewRemoveAction(RemovePayload(r)) }
