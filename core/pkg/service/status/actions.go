// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package status

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core sets a
// whole status.
func (CreatePayload) Handle(Status[any]) (Status[any], error) {
	return Status[any]{}, actions.CoreOnlyError("a status create")
}

// Handle applies the set to the status's name or labels.
func (p SetPayload) Handle(s Status[any]) (Status[any], error) {
	return apply(s, patch.Set(p))
}

// Handle applies the remove to the status's name or labels.
func (p RemovePayload) Handle(s Status[any]) (Status[any], error) {
	return apply(s, patch.Remove(p))
}

// Handle applies the insert to the status's name or labels.
func (p InsertPayload) Handle(s Status[any]) (Status[any], error) {
	return apply(s, patch.Insert(p))
}

// Handle applies the move to the status's name or labels.
func (p MovePayload) Handle(s Status[any]) (Status[any], error) {
	return apply(s, patch.Move(p))
}

func apply[A patch.Action](s Status[any], a A) (Status[any], error) {
	c, err := patch.Begin(a)
	if err == nil {
		err = s.Patch(c)
	}
	if err != nil {
		return Status[any]{}, err
	}
	return s, nil
}
