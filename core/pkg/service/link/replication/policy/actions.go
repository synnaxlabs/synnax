// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package policy

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// policy.
func (CreatePayload) Handle(Policy) (Policy, error) {
	return Policy{}, actions.CoreOnlyError("a replication policy create")
}

// Handle returns an error wrapping validate.ErrValidation, as only the Core says when a
// policy was saved.
func (SavedPayload) Handle(Policy) (Policy, error) {
	return Policy{}, actions.CoreOnlyError("the time of a save")
}

// Handle applies the set to the policy.
func (p SetPayload) Handle(policy Policy) (Policy, error) {
	return patch.Apply(policy, patch.Set(p))
}

// Handle applies the remove to the policy.
func (p RemovePayload) Handle(policy Policy) (Policy, error) {
	return patch.Apply(policy, patch.Remove(p))
}

// Handle applies the insert to the policy.
func (p InsertPayload) Handle(policy Policy) (Policy, error) {
	return patch.Apply(policy, patch.Insert(p))
}

// Handle applies the move to the policy.
func (p MovePayload) Handle(policy Policy) (Policy, error) {
	return patch.Apply(policy, patch.Move(p))
}
