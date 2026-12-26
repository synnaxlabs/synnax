// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// task.
func (CreatePayload) Handle(Task) (Task, error) {
	return Task{}, actions.CoreOnlyError("a task create")
}

// Handle applies the set to the task's name, rack, or project.
func (p SetPayload) Handle(t Task) (Task, error) {
	return patch.Apply(t, patch.Set(p))
}

// Handle applies the remove to the task's name, rack, or project.
func (p RemovePayload) Handle(t Task) (Task, error) {
	return patch.Apply(t, patch.Remove(p))
}

// Handle applies the insert to the task's name, rack, or project.
func (p InsertPayload) Handle(t Task) (Task, error) {
	return patch.Apply(t, patch.Insert(p))
}

// Handle applies the move to the task's name, rack, or project.
func (p MovePayload) Handle(t Task) (Task, error) {
	return patch.Apply(t, patch.Move(p))
}

// cursor returns the cursor of a path action, and false for a create or for an action
// with no payload of its type, which Reduce refuses.
func (a Action) cursor() (patch.Cursor, bool, error) {
	var (
		c   patch.Cursor
		err error
	)
	switch {
	case a.Type == ActionTypeSet && a.Set != nil:
		c, err = patch.Begin(patch.Set(*a.Set))
	case a.Type == ActionTypeRemove && a.Remove != nil:
		c, err = patch.Begin(patch.Remove(*a.Remove))
	case a.Type == ActionTypeInsert && a.Insert != nil:
		c, err = patch.Begin(patch.Insert(*a.Insert))
	case a.Type == ActionTypeMove && a.Move != nil:
		c, err = patch.Begin(patch.Move(*a.Move))
	default:
		return patch.Cursor{}, false, nil
	}
	return c, true, err
}
