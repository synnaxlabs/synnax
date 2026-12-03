// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package master

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// master.
func (CreatePayload) Handle(Master) (Master, error) {
	return Master{}, actions.CoreOnlyError("an EtherCAT master create")
}

// Handle applies the set to the master.
func (p SetPayload) Handle(m Master) (Master, error) { return apply(m, patch.Set(p)) }

// Handle applies the remove to the master.
func (p RemovePayload) Handle(m Master) (Master, error) {
	return apply(m, patch.Remove(p))
}

// Handle applies the insert to the master.
func (p InsertPayload) Handle(m Master) (Master, error) {
	return apply(m, patch.Insert(p))
}

// Handle applies the move to the master.
func (p MovePayload) Handle(m Master) (Master, error) { return apply(m, patch.Move(p)) }

func apply[A patch.Action](m Master, a A) (Master, error) {
	p, err := patch.Begin(a)
	if err == nil {
		err = m.Patch(p)
	}
	if err != nil {
		return Master{}, err
	}
	return m, nil
}
