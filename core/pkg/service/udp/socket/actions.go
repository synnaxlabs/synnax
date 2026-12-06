// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package socket defines the UDP sockets that a rack's Driver opens and the patch
// actions that change them.
package socket

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// socket.
func (CreatePayload) Handle(Socket) (Socket, error) {
	return Socket{}, actions.CoreOnlyError("a UDP socket create")
}

// Handle applies the set to the socket.
func (p SetPayload) Handle(s Socket) (Socket, error) {
	return patch.Apply(s, patch.Set(p))
}

// Handle applies the remove to the socket.
func (p RemovePayload) Handle(s Socket) (Socket, error) {
	return patch.Apply(s, patch.Remove(p))
}

// Handle applies the insert to the socket.
func (p InsertPayload) Handle(s Socket) (Socket, error) {
	return patch.Apply(s, patch.Insert(p))
}

// Handle applies the move to the socket.
func (p MovePayload) Handle(s Socket) (Socket, error) {
	return patch.Apply(s, patch.Move(p))
}
