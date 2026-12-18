// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil signs files as the Synnax release workflow does.
package testutil

import (
	"crypto"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/release"
)

// Signer signs files with its own keys.
type Signer struct {
	// Ed25519Key is the base64 Ed25519 public key that checks the Ed25519 statements of
	// the Signer.
	Ed25519Key string
	// MLDSAKey is the base64 ML-DSA-87 public key that checks the ML-DSA statements of
	// the Signer.
	MLDSAKey string
	ed25519  ed25519.PrivateKey
	mldsa    *mldsa.PrivateKey
}

// NewSigner returns a Signer with new keys.
func NewSigner() Signer {
	pub, key := lo.Must2(ed25519.GenerateKey(rand.Reader))
	priv := lo.Must(mldsa.GenerateKey(mldsa.MLDSA87()))
	return Signer{
		Ed25519Key: base64.StdEncoding.EncodeToString(pub),
		MLDSAKey:   base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()),
		ed25519:    key,
		mldsa:      priv,
	}
}

// SignEd25519 returns the Ed25519 signature file of data in the file name of version,
// signed under the key ID kid, as the signing tool writes it.
func (s Signer) SignEd25519(kid, name, version string, data []byte) []byte {
	return sign(s.ed25519, kid, name, version, data)
}

// SignMLDSA returns the ML-DSA signature file of data in the file name of version,
// signed under the key ID kid, as the signing tool writes it.
func (s Signer) SignMLDSA(kid, name, version string, data []byte) []byte {
	return sign(s.mldsa, kid, name, version, data)
}

func sign(priv crypto.Signer, kid, name, version string, data []byte) []byte {
	text := lo.Must(release.Sign(priv, kid, release.Statement{
		File:    name,
		Version: version,
		SHA512:  sha512.Sum512(data),
	}))
	return []byte(text + "\n")
}
