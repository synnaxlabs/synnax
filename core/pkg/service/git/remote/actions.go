// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remote

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// remote.
func (CreatePayload) Handle(Remote) (Remote, error) {
	return Remote{}, actions.CoreOnlyError("a Git remote create")
}

// Handle applies the set to the remote.
func (p SetPayload) Handle(r Remote) (Remote, error) {
	return patch.Apply(r, patch.Set(p))
}

// Handle applies the remove to the remote.
func (p RemovePayload) Handle(r Remote) (Remote, error) {
	return patch.Apply(r, patch.Remove(p))
}

// Handle applies the insert to the remote.
func (p InsertPayload) Handle(r Remote) (Remote, error) {
	return patch.Apply(r, patch.Insert(p))
}

// Handle applies the move to the remote.
func (p MovePayload) Handle(r Remote) (Remote, error) {
	return patch.Apply(r, patch.Move(p))
}
