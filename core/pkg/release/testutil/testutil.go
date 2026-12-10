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
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"slices"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/release"
	"golang.org/x/crypto/blake2b"
)

// Signer signs files with its own keys.
type Signer struct {
	// PublicKey is the minisign public key that checks the signatures of the Signer.
	PublicKey string
	// MLDSAKey is the base64 ML-DSA-87 public key that checks the statements of the
	// Signer.
	MLDSAKey string
	id       []byte
	key      ed25519.PrivateKey
	mldsa    *mldsa.PrivateKey
}

// NewSigner returns a Signer with new keys.
func NewSigner() Signer {
	pub, key := lo.Must2(ed25519.GenerateKey(rand.Reader))
	id := make([]byte, 8)
	lo.Must(rand.Read(id))
	priv := lo.Must(mldsa.GenerateKey(mldsa.MLDSA87()))
	return Signer{
		PublicKey: base64.StdEncoding.EncodeToString(
			slices.Concat([]byte("Ed"), id, pub),
		),
		MLDSAKey: base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()),
		id:       id,
		key:      key,
		mldsa:    priv,
	}
}

// Sign returns the signature file of data in the file name, in the format of the Tauri
// signer: the base64 text of a minisign signature of the BLAKE2b-512 hash of data.
func (s Signer) Sign(name string, data []byte) []byte {
	hash := blake2b.Sum512(data)
	file := ed25519.Sign(s.key, hash[:])
	trusted := fmt.Sprintf("timestamp:%d\tfile:%s", time.Now().Unix(), name)
	global := ed25519.Sign(s.key, slices.Concat(file, []byte(trusted)))
	text := fmt.Sprintf(
		"untrusted comment: signature from tauri secret key\n%s\ntrusted comment: %s\n%s\n",
		base64.StdEncoding.EncodeToString(slices.Concat([]byte("ED"), s.id, file)),
		trusted,
		base64.StdEncoding.EncodeToString(global),
	)
	return []byte(base64.StdEncoding.EncodeToString([]byte(text)))
}

// SignMLDSA returns the ML-DSA signature file of data in the file name of version,
// signed under the key ID kid, as the signing tool writes it.
func (s Signer) SignMLDSA(kid, name, version string, data []byte) []byte {
	text := lo.Must(release.Sign(s.mldsa, kid, release.Statement{
		File:    name,
		Version: version,
		SHA512:  sha512.Sum512(data),
	}))
	return []byte(text + "\n")
}
