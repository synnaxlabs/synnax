// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package controller

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// controller.
func (CreatePayload) Handle(Controller) (Controller, error) {
	return Controller{}, actions.CoreOnlyError("a Logix controller create")
}

// Handle applies the set to the controller.
func (p SetPayload) Handle(s Controller) (Controller, error) {
	return patch.Apply(s, patch.Set(p))
}

// Handle applies the remove to the controller.
func (p RemovePayload) Handle(s Controller) (Controller, error) {
	return patch.Apply(s, patch.Remove(p))
}

// Handle applies the insert to the controller.
func (p InsertPayload) Handle(s Controller) (Controller, error) {
	return patch.Apply(s, patch.Insert(p))
}

// Handle applies the move to the controller.
func (p MovePayload) Handle(s Controller) (Controller, error) {
	return patch.Apply(s, patch.Move(p))
}
