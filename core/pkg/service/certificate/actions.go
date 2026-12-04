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
		v := validate.New("certificate")
		v.Ternary("source", true, "must be stored to replace the PEM")
		return Certificate{}, v.Error()
	}
	chain, certs, err := parseChain(p.Pem)
	if err != nil {
		return Certificate{}, err
	}
	leaf := certs[0]
	if stored.PrivateKey != nil {
		_, prev, err := parseChain(stored.Pem)
		if err != nil {
			return Certificate{}, err
		}
		if !samePublicKey(prev[0].PublicKey, leaf.PublicKey) {
			v := validate.New("certificate")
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
	return edit(c, patch.Set(p).Apply)
}

// Handle applies the remove to the certificate's name.
func (p RemovePayload) Handle(c Certificate) (Certificate, error) {
	return edit(c, patch.Remove(p).Apply)
}

// Handle applies the insert to the certificate's name.
func (p InsertPayload) Handle(c Certificate) (Certificate, error) {
	return edit(c, patch.Insert(p).Apply)
}

// Handle applies the move to the certificate's name.
func (p MovePayload) Handle(c Certificate) (Certificate, error) {
	return edit(c, patch.Move(p).Apply)
}

// document is the part of a certificate that path actions edit. The chain changes only
// through a PEM replace, and the private key and the paths never change.
type document struct {
	Name string `json:"name"`
}

// edit applies a path action to a copy of the certificate's document. A document that
// gains a member it does not declare is rejected.
func edit(c Certificate, apply func(map[string]any) error) (Certificate, error) {
	base := c.Base()
	d, err := patch.Edit(document{Name: base.Name}, apply)
	if err != nil {
		return Certificate{}, err
	}
	base.Name = d.Name
	c.SetBase(base)
	return c, nil
}
