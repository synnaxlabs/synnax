// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil holds helpers for specs of the service layer.
package testutil

import (
	"crypto/mldsa"
	"time"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	licensetestutil "github.com/synnaxlabs/synnax/pkg/service/license/testutil"
)

const keyID = "test"

// Signer is a throwaway signing key and the anchor set that verifies it.
type Signer struct {
	private *mldsa.PrivateKey
	// Anchors holds the matching public key.
	Anchors license.Anchors
}

// NewSigner generates a fresh signing key.
func NewSigner() Signer {
	priv := lo.Must(mldsa.GenerateKey(mldsa.MLDSA87()))
	return Signer{private: priv, Anchors: license.Anchors{keyID: priv.PublicKey()}}
}

// Sign returns a license key carrying lic.
func (s Signer) Sign(lic license.License) string {
	return lo.Must(licensetestutil.Sign(s.private, keyID, lic))
}

// NewLicense returns a license that floats between machines and lasts fifty years.
func NewLicense() license.License {
	now := time.Now()
	exp := uint32(now.Add(50 * 365 * 24 * time.Hour).Unix())
	return license.License{
		Jti:               uuid.New(),
		Iat:               uint32(now.Unix()),
		Exp:               &exp,
		ClaimsVersion:     1,
		Organization:      uuid.New(),
		Edition:           license.EditionEnterprise,
		FingerprintScheme: 1,
		Machines:          1,
	}
}
