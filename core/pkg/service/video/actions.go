// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package video

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// video view.
func (CreatePayload) Handle(Video) (Video, error) {
	return Video{}, actions.CoreOnlyError("a video view create")
}

// Handle applies the set to the video view.
func (p SetPayload) Handle(v Video) (Video, error) {
	return patch.Apply(v, patch.Set(p))
}

// Handle applies the remove to the video view.
func (p RemovePayload) Handle(v Video) (Video, error) {
	return patch.Apply(v, patch.Remove(p))
}

// Handle applies the insert to the video view.
func (p InsertPayload) Handle(v Video) (Video, error) {
	return patch.Apply(v, patch.Insert(p))
}

// Handle applies the move to the video view.
func (p MovePayload) Handle(v Video) (Video, error) {
	return patch.Apply(v, patch.Move(p))
}

func newSetAction(s patch.Set) Action { return NewSetAction(SetPayload(s)) }

func newRemoveAction(r patch.Remove) Action { return NewRemoveAction(RemovePayload(r)) }
