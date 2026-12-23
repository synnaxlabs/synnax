// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package release

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Statement names a release file and holds its SHA-512 hash. A release signs it with
// Ed25519 and with ML-DSA-87, and a file passes only when both signatures do.
type Statement struct {
	// File is the name of the file in its release, such as synnax-v0.63.0-linux.
	File string
	// Version is the release version without a "v" prefix, such as 0.63.0.
	Version string
	// SHA512 is the SHA-512 hash of the file.
	SHA512 [sha512.Size]byte
}

const (
	// MLDSA87 is the algorithm of a statement signed with ML-DSA-87.
	MLDSA87 = "ML-DSA-87"
	// Ed25519 is the algorithm of a statement signed with Ed25519.
	Ed25519       = "Ed25519"
	statementType = "synnax-release"
)

// statementHeader is the protected header of a signed statement.
type statementHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

// statementPayload is the stored form of a Statement.
type statementPayload struct {
	File    string `json:"file"`
	Version string `json:"version"`
	SHA512  string `json:"sha512"`
}

var rawURL = base64.RawURLEncoding

// Sign returns s signed with priv under the key ID kid, in the compact form of three
// base64url parts. priv must be an ML-DSA-87 or an Ed25519 key.
func Sign(priv crypto.Signer, kid string, s Statement) (string, error) {
	alg, err := algorithmOf(priv)
	if err != nil {
		return "", err
	}
	h, err := json.Marshal(statementHeader{Alg: alg, Kid: kid, Typ: statementType})
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(statementPayload{
		File:    s.File,
		Version: s.Version,
		SHA512:  rawURL.EncodeToString(s.SHA512[:]),
	})
	if err != nil {
		return "", err
	}
	input := rawURL.EncodeToString(h) + "." + rawURL.EncodeToString(payload)
	sig, err := priv.Sign(nil, []byte(input), crypto.Hash(0))
	if err != nil {
		return "", err
	}
	return input + "." + rawURL.EncodeToString(sig), nil
}

func algorithmOf(priv crypto.Signer) (string, error) {
	switch k := priv.(type) {
	case *mldsa.PrivateKey:
		if k.PublicKey().Parameters() == mldsa.MLDSA87() {
			return MLDSA87, nil
		}
	case ed25519.PrivateKey:
		return Ed25519, nil
	}
	return "", errors.Wrapf(
		validate.ErrValidation,
		"a release statement needs an %s or %s key",
		MLDSA87,
		Ed25519,
	)
}

// verifier reports whether sig is a valid signature of message.
type verifier func(message, sig []byte) bool

// keyring holds the public keys of one algorithm by key ID.
type keyring struct {
	alg  string
	keys map[string]verifier
}

// verifyStatement checks the signed statements in text, one per line, against want. It
// skips a statement whose key ID ring does not hold. It returns ErrSignature unless one
// statement is signed by the key of ring that its key ID names and has the file,
// version, and hash of want.
func verifyStatement(ring keyring, text []byte, want Statement) error {
	for line := range strings.Lines(string(text)) {
		if verifyLine(ring, strings.TrimSpace(line), want) {
			return nil
		}
	}
	return errors.Wrapf(
		ErrSignature,
		"no trusted %s statement for %s",
		ring.alg,
		want.File,
	)
}

// verifyLine reports whether line is a statement that a key of ring signed and that
// matches want.
func verifyLine(ring keyring, line string, want Statement) bool {
	parts := strings.Split(line, ".")
	if len(parts) != 3 {
		return false
	}
	var h statementHeader
	if !decodePart(parts[0], &h) || h.Alg != ring.alg || h.Typ != statementType {
		return false
	}
	verify, ok := ring.keys[h.Kid]
	if !ok {
		return false
	}
	sig, err := rawURL.DecodeString(parts[2])
	if err != nil || !verify([]byte(parts[0]+"."+parts[1]), sig) {
		return false
	}
	var p statementPayload
	if !decodePart(parts[1], &p) {
		return false
	}
	hash, err := rawURL.DecodeString(p.SHA512)
	return err == nil &&
		p.File == want.File &&
		p.Version == want.Version &&
		bytes.Equal(hash, want.SHA512[:])
}

// parseMLDSAKey parses the base64 text of an ML-DSA-87 public key.
func parseMLDSAKey(text string) (verifier, error) {
	b, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return nil, err
	}
	key, err := mldsa.NewPublicKey(mldsa.MLDSA87(), b)
	if err != nil {
		return nil, err
	}
	return func(message, sig []byte) bool {
		return mldsa.Verify(key, message, sig, nil) == nil
	}, nil
}

// parseEd25519Key parses the base64 text of a raw Ed25519 public key.
func parseEd25519Key(text string) (verifier, error) {
	b, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return nil, err
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, errors.Newf(
			"an Ed25519 public key has %d bytes",
			ed25519.PublicKeySize,
		)
	}
	key := ed25519.PublicKey(b)
	return func(message, sig []byte) bool {
		return ed25519.Verify(key, message, sig)
	}, nil
}

func decodePart(part string, v any) bool {
	b, err := rawURL.DecodeString(part)
	return err == nil && json.Unmarshal(b, v) == nil
}
