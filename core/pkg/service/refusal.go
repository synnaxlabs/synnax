// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/x/errors"
)

// Refusal is a record or setting that the next release refuses.
type Refusal struct {
	// Kind is what the next release refuses: a user, a license key, a certificate, or
	// an OPC UA server.
	Kind string
	// Name names the refused item.
	Name string
	// Reason is why the next release refuses it.
	Reason string
}

// Refusals returns what the next release refuses. With fips, that is each user with a
// password hash other than PBKDF2, a license key bound with Argon2id fingerprints, each
// certificate that FIPS mode refuses, and each OPC UA server with the Basic256 or
// Basic128Rsa15 policy. Without fips, it is each certificate with an RSA key under 2048
// bits. Refusals returns what it read before the first error.
func (l *Layer) Refusals(
	ctx context.Context,
	snap gorp.Snapshot,
	fips bool,
) ([]Refusal, error) {
	var refusals []Refusal
	certs, err := l.Certificate.Refused(ctx, snap, fips)
	for _, c := range certs {
		refusals = append(refusals, Refusal{
			Kind:   "certificate",
			Name:   c.Name,
			Reason: c.Reason,
		})
	}
	if !fips || err != nil {
		return refusals, err
	}
	users, err := l.Password.Unapproved(ctx, snap)
	if err != nil {
		return refusals, err
	}
	for _, u := range users {
		refusals = append(refusals, Refusal{
			Kind: "user",
			Name: u,
			Reason: "its password hash is not PBKDF2. A login without FIPS mode " +
				"converts it, or an administrator can reset the password",
		})
	}
	if lic := l.License.Retrieve(); lic.License != nil && !lic.License.FIPSApproved() {
		refusals = append(refusals, Refusal{
			Kind: "license key",
			Name: lic.License.Jti.String(),
			Reason: "the key binds this computer with Argon2id fingerprints. " +
				"Get a new key at " + lic.Fingerprint.ActivationURL(""),
		})
	}
	var servers []server.Server
	if err = l.OPCUA.Servers.NewRetrieve().
		Entries(&servers).
		Exec(ctx, snap); err != nil {
		return refusals, errors.Wrap(err, "read the OPC UA servers")
	}
	for _, s := range servers {
		if policy, refused := server.FIPSRefusedPolicy(s); refused {
			refusals = append(refusals, Refusal{
				Kind:   "OPC UA server",
				Name:   s.Name,
				Reason: "it uses the " + string(policy) + " security policy",
			})
		}
	}
	return refusals, nil
}
