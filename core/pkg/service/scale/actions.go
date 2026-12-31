// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// scale.
func (CreatePayload) Handle(Scale) (Scale, error) {
	return Scale{}, actions.CoreOnlyError("a scale create")
}

// Handle applies the set to the scale.
func (p SetPayload) Handle(s Scale) (Scale, error) {
	return patch.Apply(s, patch.Set(p))
}

// Handle applies the remove to the scale.
func (p RemovePayload) Handle(s Scale) (Scale, error) {
	return patch.Apply(s, patch.Remove(p))
}

// Handle applies the insert to the scale.
func (p InsertPayload) Handle(s Scale) (Scale, error) {
	return patch.Apply(s, patch.Insert(p))
}

// Handle applies the move to the scale.
func (p MovePayload) Handle(s Scale) (Scale, error) {
	return patch.Apply(s, patch.Move(p))
}
