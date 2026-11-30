// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package slave

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// slave.
func (CreatePayload) Handle(Slave) (Slave, error) {
	return Slave{}, actions.CoreOnlyError("an EtherCAT slave create")
}

// Handle applies the set to the slave.
func (p SetPayload) Handle(s Slave) (Slave, error) { return apply(s, patch.Set(p)) }

// Handle applies the remove to the slave.
func (p RemovePayload) Handle(s Slave) (Slave, error) {
	return apply(s, patch.Remove(p))
}

// Handle applies the insert to the slave.
func (p InsertPayload) Handle(s Slave) (Slave, error) {
	return apply(s, patch.Insert(p))
}

// Handle applies the move to the slave.
func (p MovePayload) Handle(s Slave) (Slave, error) { return apply(s, patch.Move(p)) }

func apply[A patch.Action](s Slave, a A) (Slave, error) {
	p, err := patch.Begin(a)
	if err == nil {
		err = s.Patch(p)
	}
	if err != nil {
		return Slave{}, err
	}
	return s, nil
}
