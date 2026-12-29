// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ranger

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// range.
func (CreatePayload) Handle(Range) (Range, error) {
	return Range{}, actions.CoreOnlyError("a range create")
}

// Handle returns an error wrapping validate.ErrValidation, as only the Core attaches a
// configuration.
func (ConfigurationAttachedPayload) Handle(Range) (Range, error) {
	return Range{}, actions.CoreOnlyError("an attached configuration")
}

// Handle applies the set to the range.
func (p SetPayload) Handle(r Range) (Range, error) {
	return patch.Apply(r, patch.Set(p))
}

// Handle applies the remove to the range.
func (p RemovePayload) Handle(r Range) (Range, error) {
	return patch.Apply(r, patch.Remove(p))
}

// Handle applies the insert to the range.
func (p InsertPayload) Handle(r Range) (Range, error) {
	return patch.Apply(r, patch.Insert(p))
}

// Handle applies the move to the range.
func (p MovePayload) Handle(r Range) (Range, error) {
	return patch.Apply(r, patch.Move(p))
}
