// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package secret

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// ErrKeyMismatch is returned when the secrets key cannot decrypt a data key that an
// earlier start stored.
var ErrKeyMismatch = errors.New(
	"the secrets key does not match the key that encrypted this Core's secrets",
)

// EncryptionKey is a 32-byte AES-256 key.
type EncryptionKey [32]byte

// NewEncryptionKey returns a random encryption key.
func NewEncryptionKey() EncryptionKey {
	var k EncryptionKey
	lo.Must(rand.Read(k[:]))
	return k
}

// ParseEncryptionKey decodes an encryption key from standard base64. It returns a
// validation error unless s decodes to exactly 32 bytes that are not all zeros.
func ParseEncryptionKey(s string) (EncryptionKey, error) {
	var k EncryptionKey
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return EncryptionKey{}, errors.Wrap(
			validate.ErrValidation,
			"secrets key is not base64",
		)
	}
	if len(b) != len(k) {
		return EncryptionKey{}, errors.Wrapf(
			validate.ErrValidation,
			"secrets key is %d bytes, not %d",
			len(b),
			len(k),
		)
	}
	copy(k[:], b)
	if k == (EncryptionKey{}) {
		return EncryptionKey{}, errors.Wrap(
			validate.ErrValidation,
			"secrets key is all zeros",
		)
	}
	return k, nil
}

// LoadEncryptionKey reads the base64 encryption key in the file at path. When no file
// exists there, it writes a new random key to path, readable only by its owner, and
// returns it. When another process creates the file first, it returns the key in that
// file. On Windows, "its owner" also includes SYSTEM and the local Administrators
// group. There, LoadEncryptionKey also removes the access to an existing key file that
// its folder gives to other accounts: all except these, the file's owner, and the user
// of this process. It leaves access that the file's own entries give, and logs a
// warning to ins for it, or when it cannot remove the access.
func LoadEncryptionKey(ins alamos.Instrumentation, path string) (EncryptionKey, error) {
	// The read, the temporary file, and the link must all use the same path.
	path = filepath.Clean(path)
	k, err := ReadEncryptionKey(path)
	if err == nil {
		restrictToOwner(ins, path)
		return k, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return k, err
	}
	k = NewEncryptionKey()
	err = createExclusive(path, k.encode())
	if errors.Is(err, os.ErrExist) {
		return ReadEncryptionKey(path)
	}
	if err != nil {
		return EncryptionKey{}, err
	}
	return k, nil
}

// ReadEncryptionKey reads the base64 encryption key in the file at path. It returns an
// error wrapping os.ErrNotExist when there is no file, and a validation error when the
// file holds no key.
func ReadEncryptionKey(path string) (EncryptionKey, error) {
	b, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return EncryptionKey{}, err
	}
	k, err := ParseEncryptionKey(string(encoding.TrimBOM(b)))
	if err != nil {
		return EncryptionKey{}, errors.Wrapf(err, "invalid secrets key in %s", path)
	}
	return k, nil
}

// WriteEncryptionKey makes the file at path hold k as LoadEncryptionKey does, readable
// only by its owner. It leaves a file that already holds k as it is.
func WriteEncryptionKey(path string, k EncryptionKey) error {
	if held, err := ReadEncryptionKey(path); err == nil && held == k {
		return nil
	}
	return WriteFile(path, k.encode())
}

func (k EncryptionKey) encode() string {
	return base64.StdEncoding.EncodeToString(k[:])
}

// WriteFile replaces the file at path with a file that holds data and that only its
// owner can read. The new file appears with all of data, and it is on disk when
// WriteFile returns.
func WriteFile(path, data string) error {
	path = filepath.Clean(path)
	if err := xfs.RemoveFile(path); err != nil {
		return err
	}
	return createExclusive(path, data)
}

// createExclusive creates a file at path that holds data and that only its owner can
// read. It returns an error that wraps os.ErrExist when the file exists. The file
// appears with all of data, so a reader never sees it partly written, and it is on disk
// when createExclusive returns.
func createExclusive(path, data string) (err error) {
	dir := filepath.Dir(path)
	tmp, err := createTemp(dir, filepath.Base(path)+".")
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, xfs.RemoveFile(tmp.Name())) }()
	_, err = tmp.WriteString(data)
	err = errors.Combine(err, tmp.Sync())
	if err := errors.Combine(err, tmp.Close()); err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), path); err != nil {
		return err
	}
	return syncDir(dir)
}

// CheckEncryptionKey returns ErrKeyMismatch when k cannot decrypt the data key of the
// stored secrets. On a DB with no such data key, it creates one under k.
func CheckEncryptionKey(ctx context.Context, db *gorp.DB, k EncryptionKey) error {
	_, err := openSecretCipher(ctx, db, k)
	return err
}

func openSecretCipher(
	ctx context.Context,
	db *gorp.DB,
	k EncryptionKey,
) (cipher.AEAD, error) {
	return OpenCipher(ctx, db, k, dataKeyName)
}

// OpenCipher returns an AEAD under a data key that db stores at dataKeyKey, encrypted
// under k. The first call for a dataKeyKey creates its data key, so callers must not
// make first calls for the same dataKeyKey at once. It returns ErrKeyMismatch when k
// cannot decrypt the stored data key.
func OpenCipher(
	ctx context.Context,
	db *gorp.DB,
	k EncryptionKey,
	dataKeyKey string,
) (cipher.AEAD, error) {
	outer, err := newAEAD(k)
	if err != nil {
		return nil, err
	}
	dataKey, err := loadDataKey(ctx, db, outer, []byte(dataKeyKey))
	if err != nil {
		return nil, err
	}
	return newAEAD(dataKey)
}

func newAEAD(k EncryptionKey) (cipher.AEAD, error) {
	block, err := aes.NewCipher(k[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func loadDataKey(
	ctx context.Context,
	db *gorp.DB,
	outer cipher.AEAD,
	dataKeyKey []byte,
) (EncryptionKey, error) {
	sealed, closer, err := db.Get(dataKeyKey)
	if errors.Is(err, query.ErrNotFound) {
		dataKey := NewEncryptionKey()
		sealed = outer.Seal(nil, nil, dataKey[:], dataKeyKey)
		if err := db.Set(ctx, dataKeyKey, sealed); err != nil {
			return EncryptionKey{}, err
		}
		return dataKey, nil
	}
	if err != nil {
		return EncryptionKey{}, err
	}
	plain, openErr := outer.Open(nil, nil, sealed, dataKeyKey)
	if err := closer.Close(); err != nil {
		return EncryptionKey{}, err
	}
	if openErr != nil {
		return EncryptionKey{}, ErrKeyMismatch
	}
	return EncryptionKey(plain), nil
}
