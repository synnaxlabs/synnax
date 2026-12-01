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
func (p SetPayload) Handle(s Socket) (Socket, error) { return apply(s, patch.Set(p)) }

// Handle applies the remove to the socket.
func (p RemovePayload) Handle(s Socket) (Socket, error) {
	return apply(s, patch.Remove(p))
}

// Handle applies the insert to the socket.
func (p InsertPayload) Handle(s Socket) (Socket, error) {
	return apply(s, patch.Insert(p))
}

// Handle applies the move to the socket.
func (p MovePayload) Handle(s Socket) (Socket, error) { return apply(s, patch.Move(p)) }

func apply[A patch.Action](s Socket, a A) (Socket, error) {
	c, err := patch.Begin(a)
	if err == nil {
		err = s.Patch(c)
	}
	if err != nil {
		return Socket{}, err
	}
	return s, nil
}
