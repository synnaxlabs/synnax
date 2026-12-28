// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// link.
func (CreatePayload) Handle(Link) (Link, error) {
	return Link{}, actions.CoreOnlyError("a link create")
}

// Handle applies the set to the link.
func (p SetPayload) Handle(l Link) (Link, error) {
	return patch.Apply(l, patch.Set(p))
}

// Handle applies the remove to the link.
func (p RemovePayload) Handle(l Link) (Link, error) {
	return patch.Apply(l, patch.Remove(p))
}

// Handle applies the insert to the link.
func (p InsertPayload) Handle(l Link) (Link, error) {
	return patch.Apply(l, patch.Insert(p))
}

// Handle applies the move to the link.
func (p MovePayload) Handle(l Link) (Link, error) {
	return patch.Apply(l, patch.Move(p))
}
