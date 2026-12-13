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
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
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
	// weaker returns true when hash, which the hasher made, has weaker parameters than
	// the hashes the hasher makes now: for Argon2id, less memory, or the same memory
	// and less time; for PBKDF2, fewer iterations.
	weaker(hash []byte) bool
}

const (
	saltLen = 16
	keyLen  = 32
)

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

// argon2id makes hashes with its memory in KiB and its time. A check reads the
// parameters from the hash.
type argon2id struct{ memory, time uint32 }

const (
	argon2idTag     = "$argon2id$"
	argon2idThreads = 1
)

// owaspArgon2id uses the parameters OWASP recommends.
var owaspArgon2id = argon2id{memory: 19 * 1024, time: 2}

func (a argon2id) hash(plaintext string) ([]byte, error) {
	s, err := salt()
	if err != nil {
		return nil, err
	}
	key := argon2.IDKey(
		[]byte(plaintext),
		s,
		a.time,
		a.memory,
		argon2idThreads,
		keyLen,
	)
	return fmt.Appendf(nil,
		"%sv=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2idTag,
		argon2.Version,
		a.memory,
		a.time,
		argon2idThreads,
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

func (argon2id) verify(hash []byte, plaintext string) error {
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

func (argon2id) made(hash []byte) bool {
	return bytes.HasPrefix(hash, []byte(argon2idTag))
}

func (a argon2id) weaker(hash []byte) bool {
	params, _, _, err := phc(hash)
	if err != nil {
		return false
	}
	memory, time, _, err := argon2idParams(params)
	return err == nil &&
		(memory < a.memory || (memory == a.memory && time < a.time))
}

// pbkdf2SHA256 is the one password hash NIST approves. It makes hashes with its
// iteration count, and a check reads the count from the hash.
type pbkdf2SHA256 struct{ iterations int }

const pbkdf2Tag = "$pbkdf2-sha256$"

// owaspPBKDF2 uses the iteration count OWASP recommends.
var owaspPBKDF2 = pbkdf2SHA256{iterations: 600_000}

func (p pbkdf2SHA256) hash(plaintext string) ([]byte, error) {
	s, err := salt()
	if err != nil {
		return nil, err
	}
	key, err := pbkdf2.Key(sha256.New, plaintext, s, p.iterations, keyLen)
	if err != nil {
		return nil, err
	}
	return fmt.Appendf(nil,
		"%si=%d$%s$%s",
		pbkdf2Tag,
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

func (pbkdf2SHA256) verify(hash []byte, plaintext string) error {
	params, s, key, err := phc(hash)
	if err != nil {
		return err
	}
	iterations, err := pbkdf2Iterations(params)
	if err != nil {
		return err
	}
	computed, err := pbkdf2.Key(sha256.New, plaintext, s, iterations, len(key))
	if err != nil {
		return errors.Combine(errMalformedHash, err)
	}
	return compare(key, computed)
}

func (pbkdf2SHA256) made(hash []byte) bool {
	return bytes.HasPrefix(hash, []byte(pbkdf2Tag))
}

func (p pbkdf2SHA256) weaker(hash []byte) bool {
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

// hashers allows only PBKDF2 in either role when fips is on. With weak on, new hashes
// take the least work each algorithm allows.
func hashers(fips, weak bool) (current hasher, accepted []verifier) {
	a, p := owaspArgon2id, owaspPBKDF2
	if weak {
		a = argon2id{memory: 8 * argon2idThreads, time: 1}
		p = pbkdf2SHA256{iterations: 1}
	}
	if fips {
		return p, []verifier{p}
	}
	return a, []verifier{a, bcryptVerifier{}, p}
}
