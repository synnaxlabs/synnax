// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package secret

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// secret.
func (CreatePayload) Handle(Secret) (Secret, error) {
	return Secret{}, actions.CoreOnlyError("a secret create")
}

// Handle returns an error, as only Writer.Apply, which holds the encryption key,
// replaces a value.
func (ReplaceValuePayload) Handle(Secret) (Secret, error) {
	return Secret{}, errors.New("a value replace needs the writer of the secret")
}

// Handle returns an error wrapping validate.ErrValidation, as only the Core reports a
// changed value.
func (ValueChangedPayload) Handle(Secret) (Secret, error) {
	return Secret{}, actions.CoreOnlyError("a value change")
}

// Handle applies the set to the secret's name.
func (p SetPayload) Handle(s Secret) (Secret, error) {
	return edit(s, patch.Set(p))
}

// Handle applies the remove to the secret's name.
func (p RemovePayload) Handle(s Secret) (Secret, error) {
	return edit(s, patch.Remove(p))
}

// Handle applies the insert to the secret's name.
func (p InsertPayload) Handle(s Secret) (Secret, error) {
	return edit(s, patch.Insert(p))
}

// Handle applies the move to the secret's name.
func (p MovePayload) Handle(s Secret) (Secret, error) {
	return edit(s, patch.Move(p))
}

// document is the part of a secret that path actions edit. The value changes through a
// value replace, and the filename only through a create.
type document struct {
	Handle handle.Handle `json:"handle"`
	Name   string        `json:"name"`
}

// edit applies a path action to a copy of the secret's document. An action outside the
// document, such as a path to the secret's value, is rejected.
func edit(s Secret, a patch.Action) (Secret, error) {
	base := s.Base()
	d, err := patch.Edit(document{Handle: base.Handle, Name: base.Name}, a)
	if err != nil {
		return Secret{}, err
	}
	base.Handle, base.Name = d.Handle, d.Name
	s.SetBase(base)
	return s, nil
}
