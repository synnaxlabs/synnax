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

// A check takes its cost from the stored hash. These bounds hold every hash that a Core
// stores, and keep a corrupt one from a panic, a lack of memory, or a check that does
// not end.
const (
	minKeyLen           = sha256.Size
	maxKeyLen           = sha512.Size
	maxArgon2idMemory   = 64 * 1024 // KiB
	maxArgon2idTime     = 4
	maxArgon2idThreads  = 4
	maxPBKDF2Iterations = 1_000_000
	maxBcryptCost       = 12
)

// verifier checks the hashes one algorithm tagged.
type verifier interface {
	// verify returns nil when plaintext matches hash, [auth.ErrInvalidCredentials]
	// when it does not, and another error when hash is malformed.
	verify(hash []byte, plaintext string) error
	made(hash []byte) bool
}

const saltLen = 16

// salt returns a random salt. It panics when the system source of randomness fails.
func salt() []byte {
	s := make([]byte, saltLen)
	if _, err := rand.Read(s); err != nil {
		panic(err)
	}
	return s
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
	if len(key) < minKeyLen || len(key) > maxKeyLen {
		return "", nil, nil, errors.Wrapf(errMalformedHash, "key of %d bytes", len(key))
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
func argon2idHash(plaintext string, memory, time uint32) []byte {
	s := salt()
	key := argon2.IDKey([]byte(plaintext), s, time, memory, 1, 32)
	return fmt.Appendf(nil,
		"%sv=%d$m=%d,t=%d,p=1$%s$%s",
		argon2idTag,
		argon2.Version,
		memory,
		time,
		b64.EncodeToString(s),
		b64.EncodeToString(key),
	)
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
		return 0, 0, 0, errors.Combine(errMalformedHash, err)
	}
	// Argon2 needs 8 KiB for each thread.
	if threads < 1 || threads > maxArgon2idThreads ||
		time < 1 || time > maxArgon2idTime ||
		memory < 8*uint32(threads) || memory > maxArgon2idMemory {
		return 0, 0, 0, errors.Wrapf(
			errMalformedHash,
			"Argon2id parameters %s are out of bounds",
			params,
		)
	}
	return memory, time, threads, nil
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

// hash panics when PBKDF2 refuses the hasher's key length, salt length, or HMAC hash.
// These are constants that PBKDF2 accepts in both modes, so a panic is a bug.
func (p pbkdf2Hasher) hash(plaintext string) []byte {
	s := salt()
	key, err := pbkdf2.Key(p.hmac.New, plaintext, s, p.iterations, p.keyLen)
	if err != nil {
		panic(err)
	}
	return fmt.Appendf(nil,
		"%si=%d$%s$%s",
		p.tag,
		p.iterations,
		b64.EncodeToString(s),
		b64.EncodeToString(key),
	)
}

// pbkdf2Iterations reads the iteration count of a PBKDF2 hash.
func pbkdf2Iterations(params string) (iterations int, err error) {
	if _, err = fmt.Sscanf(params, "i=%d", &iterations); err != nil {
		return 0, errors.Combine(errMalformedHash, err)
	}
	if iterations < 1 || iterations > maxPBKDF2Iterations {
		return 0, errors.Wrapf(
			errMalformedHash,
			"PBKDF2 iterations %d are out of bounds",
			iterations,
		)
	}
	return iterations, nil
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

// weaker returns true when hash, which p made, has fewer iterations than the hashes p
// makes now.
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
	cost, err := bcrypt.Cost(hash)
	if err != nil {
		return errors.Combine(errMalformedHash, err)
	}
	if cost > maxBcryptCost {
		return errors.Wrapf(errMalformedHash, "bcrypt cost %d is out of bounds", cost)
	}
	err = bcrypt.CompareHashAndPassword(hash, []byte(plaintext))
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
// at the parameters of earlier releases. A failed login checks the Argon2id pad unless
// the stored hash is Argon2id, and the PBKDF2 pad unless the stored hash is PBKDF2 or
// bcrypt, so it runs one check of each pad's kind.
func hashers(
	fips, weak bool,
) (current pbkdf2Hasher, accepted []verifier, pads []pad) {
	p := owaspPBKDF2SHA512
	memory, time := uint32(19*1024), uint32(2)
	if weak {
		p.iterations = 1
		memory, time = 8, 1
	}
	pads = append(make([]pad, 0, 2), pad{verifier: p, dummy: p.hash("dummy")})
	if fips {
		return p, []verifier{p, owaspPBKDF2SHA256}, pads
	}
	pads = append(pads, pad{
		verifier: argon2idVerifier{},
		dummy:    argon2idHash("dummy", memory, time),
	})
	accepted = []verifier{p, owaspPBKDF2SHA256, argon2idVerifier{}, bcryptVerifier{}}
	return p, accepted, pads
}
