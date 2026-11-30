// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package broker

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// broker.
func (CreatePayload) Handle(Broker) (Broker, error) {
	return Broker{}, actions.CoreOnlyError("an MQTT broker create")
}

// Handle applies the set to the broker.
func (p SetPayload) Handle(b Broker) (Broker, error) {
	return apply(b, patch.Set(p))
}

// Handle applies the remove to the broker.
func (p RemovePayload) Handle(b Broker) (Broker, error) {
	return apply(b, patch.Remove(p))
}

// Handle applies the insert to the broker.
func (p InsertPayload) Handle(b Broker) (Broker, error) {
	return apply(b, patch.Insert(p))
}

// Handle applies the move to the broker.
func (p MovePayload) Handle(b Broker) (Broker, error) {
	return apply(b, patch.Move(p))
}

func apply[A patch.Action](b Broker, a A) (Broker, error) {
	c, err := patch.Begin(a)
	if err == nil {
		err = b.Patch(c)
	}
	if err != nil {
		return Broker{}, err
	}
	return b, nil
}
