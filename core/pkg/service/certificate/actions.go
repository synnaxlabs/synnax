// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/validate"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// certificate.
func (CreatePayload) Handle(Certificate) (Certificate, error) {
	return Certificate{}, actions.CoreOnlyError("a certificate create")
}

// Handle replaces the PEM of a stored certificate and reads the details of its leaf. It
// returns an error wrapping validate.ErrValidation for a file certificate, an invalid
// PEM, or a leaf that does not match the saved private key.
func (p ReplacePemPayload) Handle(c Certificate) (Certificate, error) {
	stored, ok := c.Variant.(StoredCertificate)
	if !ok {
		v := validate.New()
		v.Ternary("source", true, "must be stored to replace the PEM")
		return Certificate{}, v.Error()
	}
	chain, leaf, err := parseChain(p.Pem)
	if err != nil {
		return Certificate{}, err
	}
	if stored.PrivateKey != nil {
		_, prevLeaf, err := parseChain(stored.Pem)
		if err != nil {
			return Certificate{}, err
		}
		if !samePublicKey(prevLeaf.PublicKey, leaf.PublicKey) {
			v := validate.New()
			v.Ternary("pem", true, "must match the saved private key")
			return Certificate{}, v.Error()
		}
	}
	stored.Pem = chain
	stored.Details = newDetails(leaf)
	c.Variant = stored
	return c, nil
}

// Handle returns an error wrapping validate.ErrValidation, as only the Core reports a
// changed PEM.
func (PemChangedPayload) Handle(Certificate) (Certificate, error) {
	return Certificate{}, actions.CoreOnlyError("a PEM change")
}

// Handle applies the set to the certificate's name.
func (p SetPayload) Handle(c Certificate) (Certificate, error) {
	return edit(c, patch.Set(p))
}

// Handle applies the remove to the certificate's name.
func (p RemovePayload) Handle(c Certificate) (Certificate, error) {
	return edit(c, patch.Remove(p))
}

// Handle applies the insert to the certificate's name.
func (p InsertPayload) Handle(c Certificate) (Certificate, error) {
	return edit(c, patch.Insert(p))
}

// Handle applies the move to the certificate's name.
func (p MovePayload) Handle(c Certificate) (Certificate, error) {
	return edit(c, patch.Move(p))
}

// document is the part of a certificate that path actions edit. The chain changes only
// through a PEM replace, and the private key and the paths never change.
type document struct {
	Handle handle.Handle `json:"handle"`
	Name   string        `json:"name"`
}

// edit applies a path action to a copy of the certificate's document. An action outside
// the document is rejected.
func edit(c Certificate, a patch.Action) (Certificate, error) {
	base := c.Base()
	d, err := patch.Edit(document{Handle: base.Handle, Name: base.Name}, a)
	if err != nil {
		return Certificate{}, err
	}
	base.Handle, base.Name = d.Handle, d.Name
	c.SetBase(base)
	return c, nil
}
