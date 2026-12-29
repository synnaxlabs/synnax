// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package camera

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// camera.
func (CreatePayload) Handle(Camera) (Camera, error) {
	return Camera{}, actions.CoreOnlyError("an RTSP camera create")
}

// Handle applies the set to the camera.
func (p SetPayload) Handle(c Camera) (Camera, error) {
	return patch.Apply(c, patch.Set(p))
}

// Handle applies the remove to the camera.
func (p RemovePayload) Handle(c Camera) (Camera, error) {
	return patch.Apply(c, patch.Remove(p))
}

// Handle applies the insert to the camera.
func (p InsertPayload) Handle(c Camera) (Camera, error) {
	return patch.Apply(c, patch.Insert(p))
}

// Handle applies the move to the camera.
func (p MovePayload) Handle(c Camera) (Camera, error) {
	return patch.Apply(c, patch.Move(p))
}
