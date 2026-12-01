// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package port defines the serial ports that a rack's Driver opens, and the actions
// that change their settings. Only the Core creates a port.
package port

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// port.
func (CreatePayload) Handle(Port) (Port, error) {
	return Port{}, actions.CoreOnlyError("a serial port create")
}

// Handle applies the set to the port.
func (p SetPayload) Handle(s Port) (Port, error) { return apply(s, patch.Set(p)) }

// Handle applies the remove to the port.
func (p RemovePayload) Handle(s Port) (Port, error) {
	return apply(s, patch.Remove(p))
}

// Handle applies the insert to the port.
func (p InsertPayload) Handle(s Port) (Port, error) {
	return apply(s, patch.Insert(p))
}

// Handle applies the move to the port.
func (p MovePayload) Handle(s Port) (Port, error) { return apply(s, patch.Move(p)) }

func apply[A patch.Action](s Port, a A) (Port, error) {
	c, err := patch.Begin(a)
	if err == nil {
		err = s.Patch(c)
	}
	if err != nil {
		return Port{}, err
	}
	return s, nil
}
