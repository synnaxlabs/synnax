// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package bus defines the CAN buses that a rack's Driver opens, and the actions
// that change their settings. Only the Core creates a bus.
package bus

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// bus.
func (CreatePayload) Handle(Bus) (Bus, error) {
	return Bus{}, actions.CoreOnlyError("a CAN bus create")
}

// Handle applies the set to the bus.
func (p SetPayload) Handle(s Bus) (Bus, error) {
	return patch.Apply(s, patch.Set(p))
}

// Handle applies the remove to the bus.
func (p RemovePayload) Handle(s Bus) (Bus, error) {
	return patch.Apply(s, patch.Remove(p))
}

// Handle applies the insert to the bus.
func (p InsertPayload) Handle(s Bus) (Bus, error) {
	return patch.Apply(s, patch.Insert(p))
}

// Handle applies the move to the bus.
func (p MovePayload) Handle(s Bus) (Bus, error) {
	return patch.Apply(s, patch.Move(p))
}
