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
	"crypto/mldsa"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Statement names a release file and holds its SHA-512 hash. Its ML-DSA-87 signature
// is the second signature of the file, next to the minisign signature.
type Statement struct {
	// File is the name of the file in its release, such as synnax-v0.63.0-linux.
	File string
	// Version is the release version without a "v" prefix, such as 0.63.0.
	Version string
	// SHA512 is the SHA-512 hash of the file.
	SHA512 [sha512.Size]byte
}

const (
	statementAlgorithm = "ML-DSA-87"
	statementType      = "synnax-release"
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
// base64url parts. priv must be an ML-DSA-87 key.
func Sign(priv *mldsa.PrivateKey, kid string, s Statement) (string, error) {
	if priv.PublicKey().Parameters() != mldsa.MLDSA87() {
		return "", errors.Wrapf(
			validate.ErrValidation,
			"a release statement needs an %s key",
			statementAlgorithm,
		)
	}
	h, err := json.Marshal(statementHeader{
		Alg: statementAlgorithm,
		Kid: kid,
		Typ: statementType,
	})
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
	sig, err := priv.Sign(nil, []byte(input), nil)
	if err != nil {
		return "", err
	}
	return input + "." + rawURL.EncodeToString(sig), nil
}

// VerifyStatement checks the signed statements in text, one per line, against want.
// It skips a statement whose key ID keys does not hold. It returns ErrSignature unless
// one statement is signed by its ML-DSA-87 key in keys and has the file, version, and
// hash of want.
func VerifyStatement(
	keys map[string]*mldsa.PublicKey,
	text []byte,
	want Statement,
) error {
	for line := range strings.Lines(string(text)) {
		if verifyLine(keys, strings.TrimSpace(line), want) {
			return nil
		}
	}
	return errors.Wrapf(ErrSignature, "no trusted ML-DSA statement for %s", want.File)
}

// verifyLine reports whether line is a statement that a key of keys signed and that
// matches want.
func verifyLine(keys map[string]*mldsa.PublicKey, line string, want Statement) bool {
	parts := strings.Split(line, ".")
	if len(parts) != 3 {
		return false
	}
	var h statementHeader
	if !decodePart(parts[0], &h) ||
		h.Alg != statementAlgorithm ||
		h.Typ != statementType {
		return false
	}
	key, ok := keys[h.Kid]
	if !ok || key.Parameters() != mldsa.MLDSA87() {
		return false
	}
	sig, err := rawURL.DecodeString(parts[2])
	if err != nil ||
		mldsa.Verify(key, []byte(parts[0]+"."+parts[1]), sig, nil) != nil {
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

func decodePart(part string, v any) bool {
	b, err := rawURL.DecodeString(part)
	return err == nil && json.Unmarshal(b, v) == nil
}
