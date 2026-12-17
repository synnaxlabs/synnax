// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package password

import (
	"bytes"
	"crypto"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/x/errors"
	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

var errMalformedHash = errors.New("malformed password hash")

// verifier checks the hashes one algorithm tagged.
type verifier interface {
	// verify returns nil when plaintext matches hash, [auth.ErrInvalidCredentials]
	// when it does not, and another error when hash is malformed.
	verify(hash []byte, plaintext string) error
	made(hash []byte) bool
}

type hasher interface {
	verifier
	hash(plaintext string) ([]byte, error)
	// weaker returns true when hash, which the hasher made, has fewer iterations than
	// the hashes the hasher makes now.
	weaker(hash []byte) bool
}

const saltLen = 16

func salt() ([]byte, error) {
	s := make([]byte, saltLen)
	_, err := rand.Read(s)
	return s, err
}

var b64 = base64.RawStdEncoding

// phc splits a PHC-formatted hash, "$id$params$salt$hash", into its params, salt,
// and key.
func phc(hash []byte) (params string, salt, key []byte, err error) {
	parts := strings.Split(string(hash), "$")
	if len(parts) == 5 {
		parts = append(parts[:2], append([]string{""}, parts[2:]...)...)
	}
	if len(parts) != 6 {
		return "", nil, nil, errMalformedHash
	}
	if salt, err = b64.DecodeString(parts[4]); err != nil {
		return "", nil, nil, errors.Combine(errMalformedHash, err)
	}
	if key, err = b64.DecodeString(parts[5]); err != nil {
		return "", nil, nil, errors.Combine(errMalformedHash, err)
	}
	return parts[3], salt, key, nil
}

func compare(stored, computed []byte) error {
	if subtle.ConstantTimeCompare(stored, computed) != 1 {
		return auth.ErrInvalidCredentials
	}
	return nil
}

// argon2idVerifier only checks hashes stored before PBKDF2; it never makes one. A check
// reads the parameters from the hash.
type argon2idVerifier struct{}

const argon2idTag = "$argon2id$"

// argon2idHash hashes plaintext with Argon2id, one thread, and a 32-byte output.
func argon2idHash(plaintext string, memory, time uint32) ([]byte, error) {
	s, err := salt()
	if err != nil {
		return nil, err
	}
	key := argon2.IDKey([]byte(plaintext), s, time, memory, 1, 32)
	return fmt.Appendf(nil,
		"%sv=%d$m=%d,t=%d,p=1$%s$%s",
		argon2idTag,
		argon2.Version,
		memory,
		time,
		b64.EncodeToString(s),
		b64.EncodeToString(key),
	), nil
}

// argon2idParams reads the memory, time, and threads of an Argon2id hash.
func argon2idParams(params string) (memory, time uint32, threads uint8, err error) {
	if _, err = fmt.Sscanf(
		params,
		"m=%d,t=%d,p=%d",
		&memory,
		&time,
		&threads,
	); err != nil {
		err = errors.Combine(errMalformedHash, err)
	}
	return memory, time, threads, err
}

func (argon2idVerifier) verify(hash []byte, plaintext string) error {
	params, s, key, err := phc(hash)
	if err != nil {
		return err
	}
	memory, time, threads, err := argon2idParams(params)
	if err != nil {
		return err
	}
	computed := argon2.IDKey(
		[]byte(plaintext),
		s,
		time,
		memory,
		threads,
		uint32(len(key)),
	)
	return compare(key, computed)
}

func (argon2idVerifier) made(hash []byte) bool {
	return bytes.HasPrefix(hash, []byte(argon2idTag))
}

// pbkdf2Hasher makes PBKDF2 hashes, the one password hash NIST approves, with its HMAC
// hash and iteration count. A check reads the count from the hash. It stays comparable,
// so a check can tell the current hasher from the others.
type pbkdf2Hasher struct {
	tag        string
	hmac       crypto.Hash
	keyLen     int
	iterations int
}

// owaspPBKDF2SHA512 uses the iteration count OWASP recommends for HMAC-SHA-512, and an
// output of one SHA-512 block.
var owaspPBKDF2SHA512 = pbkdf2Hasher{
	tag:        "$pbkdf2-sha512$",
	hmac:       crypto.SHA512,
	keyLen:     sha512.Size,
	iterations: 220_000,
}

// owaspPBKDF2SHA256 only checks hashes that a Core with FIPS stored before
// HMAC-SHA-512.
var owaspPBKDF2SHA256 = pbkdf2Hasher{
	tag:        "$pbkdf2-sha256$",
	hmac:       crypto.SHA256,
	keyLen:     sha256.Size,
	iterations: 600_000,
}

func (p pbkdf2Hasher) hash(plaintext string) ([]byte, error) {
	s, err := salt()
	if err != nil {
		return nil, err
	}
	key, err := pbkdf2.Key(p.hmac.New, plaintext, s, p.iterations, p.keyLen)
	if err != nil {
		return nil, err
	}
	return fmt.Appendf(nil,
		"%si=%d$%s$%s",
		p.tag,
		p.iterations,
		b64.EncodeToString(s),
		b64.EncodeToString(key),
	), nil
}

// pbkdf2Iterations reads the iteration count of a PBKDF2 hash.
func pbkdf2Iterations(params string) (iterations int, err error) {
	if _, err = fmt.Sscanf(params, "i=%d", &iterations); err != nil {
		err = errors.Combine(errMalformedHash, err)
	}
	return iterations, err
}

func (p pbkdf2Hasher) verify(hash []byte, plaintext string) error {
	params, s, key, err := phc(hash)
	if err != nil {
		return err
	}
	iterations, err := pbkdf2Iterations(params)
	if err != nil {
		return err
	}
	computed, err := pbkdf2.Key(p.hmac.New, plaintext, s, iterations, len(key))
	if err != nil {
		return errors.Combine(errMalformedHash, err)
	}
	return compare(key, computed)
}

func (p pbkdf2Hasher) made(hash []byte) bool {
	return bytes.HasPrefix(hash, []byte(p.tag))
}

func (p pbkdf2Hasher) weaker(hash []byte) bool {
	params, _, _, err := phc(hash)
	if err != nil {
		return false
	}
	iterations, err := pbkdf2Iterations(params)
	return err == nil && iterations < p.iterations
}

// bcryptVerifier only checks hashes stored before Argon2id; it never makes one.
type bcryptVerifier struct{}

func (bcryptVerifier) verify(hash []byte, plaintext string) error {
	err := bcrypt.CompareHashAndPassword(hash, []byte(plaintext))
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		return auth.ErrInvalidCredentials
	}
	if err != nil {
		return errors.Combine(errMalformedHash, err)
	}
	return nil
}

func (bcryptVerifier) made(hash []byte) bool {
	return bytes.HasPrefix(hash, []byte("$2"))
}

// pad is a hash that a failed login checks when the stored hash has another algorithm.
type pad struct {
	verifier
	dummy []byte
}

// hashers makes new hashes with PBKDF2 and HMAC-SHA-512 in both modes. It accepts only
// PBKDF2 hashes when fips is on. With weak on, new hashes take one iteration.
//
// pads holds a dummy hash for the current algorithm and, without fips, one for Argon2id
// at the parameters of earlier releases. A failed login checks each pad whose
// algorithm the stored hash does not have, so an unknown username, a current hash, and
// an Argon2id hash cost one check of each. A bcrypt hash or a PBKDF2 hash with
// HMAC-SHA-256 costs one extra check.
func hashers(
	fips, weak bool,
) (current hasher, accepted []verifier, pads []pad, err error) {
	p := owaspPBKDF2SHA512
	memory, time := uint32(19*1024), uint32(2)
	if weak {
		p.iterations = 1
		memory, time = 8, 1
	}
	dummy, err := p.hash("dummy")
	if err != nil {
		return nil, nil, nil, err
	}
	pads = append(make([]pad, 0, 2), pad{verifier: p, dummy: dummy})
	if fips {
		return p, []verifier{p, owaspPBKDF2SHA256}, pads, nil
	}
	if dummy, err = argon2idHash("dummy", memory, time); err != nil {
		return nil, nil, nil, err
	}
	pads = append(pads, pad{verifier: argon2idVerifier{}, dummy: dummy})
	accepted = []verifier{p, owaspPBKDF2SHA256, argon2idVerifier{}, bcryptVerifier{}}
	return p, accepted, pads, nil
}
