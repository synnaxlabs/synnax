// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"slices"
	"strings"
	"uuid"
)

const tokenPrefix = "sys_"

const secretLen = 32

var tokenEncoding = base64.RawURLEncoding

// sha384Tag starts each hash that [HashSecret] makes. A hash without a tag is the
// SHA-256 hash that earlier releases stored.
const sha384Tag byte = 1

// NewToken returns a token made of prefix, key, and a random secret, and the
// [HashSecret] of the secret to store in place of the token.
func NewToken(prefix string, key uuid.UUID) (token string, hash []byte, err error) {
	secret := make([]byte, secretLen)
	if _, err = rand.Read(secret); err != nil {
		return "", nil, err
	}
	raw := slices.Concat(key[:], secret)
	return prefix + tokenEncoding.EncodeToString(raw), HashSecret(secret), nil
}

// ParseToken returns the key and secret of a token made by [NewToken] with the same
// prefix. It returns [ErrInvalidToken] for a malformed token.
func ParseToken(prefix, token string) (key uuid.UUID, secret []byte, err error) {
	if !strings.HasPrefix(token, prefix) {
		return uuid.Nil(), nil, ErrInvalidToken
	}
	raw, err := tokenEncoding.DecodeString(strings.TrimPrefix(token, prefix))
	if err != nil || len(raw) != 16+secretLen {
		return uuid.Nil(), nil, ErrInvalidToken
	}
	copy(key[:], raw[:16])
	return key, raw[16:], nil
}

// HashSecret returns the SHA-384 hash of secret, tagged with its algorithm.
func HashSecret(secret []byte) []byte {
	sum := sha512.Sum384(secret)
	return slices.Concat([]byte{sha384Tag}, sum[:])
}

// MatchSecret reports whether hash is the hash of secret, in constant time. It also
// accepts an untagged SHA-256 hash, and then returns stale as true, so the caller can
// store [HashSecret] in its place.
func MatchSecret(hash, secret []byte) (match, stale bool) {
	if len(hash) == sha256.Size {
		sum := sha256.Sum256(secret)
		return subtle.ConstantTimeCompare(hash, sum[:]) == 1, true
	}
	if len(hash) != 1+sha512.Size384 || hash[0] != sha384Tag {
		return false, false
	}
	sum := sha512.Sum384(secret)
	return subtle.ConstantTimeCompare(hash[1:], sum[:]) == 1, false
}
