// Copyright 2027 Synnax Labs, Inc.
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
	"crypto/cipher"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
)

const (
	dataKeyName     = "sy_secret_data_key"
	resetPendingKey = "sy_secrets_key_reset_pending"
	resetAllowedKey = "sy_secrets_key_reset_allowed"
)

// AllowReset lets the next start on the store of w call ResetEncryptionKey with no
// setting of its own. ResetEncryptionKey takes the permission back, so it holds for one
// start.
func AllowReset(ctx context.Context, w kv.Writer) error {
	return w.Set(ctx, []byte(resetAllowedKey), []byte{1})
}

// ResetAllowed reports whether AllowReset allowed a reset that no start has checked
// yet.
func ResetAllowed(r kv.Reader) (bool, error) { return isMarked(r, resetAllowedKey) }

// ResetEncryptionKey starts a reset when k cannot decrypt a data key that db stores for
// the secrets or at one of dataKeyKeys. In one transaction, it checks these data keys,
// deletes each of them, and marks the reset as pending. When k decrypts all of them, it
// starts no reset. In both cases, the transaction takes back the permission of
// AllowReset. The caller then opens the services that make new data keys under k,
// clears each value that an old data key encrypted, and calls FinishReset. A reset
// stays pending until FinishReset runs, so a start that stops before then can finish
// it.
func ResetEncryptionKey(
	ctx context.Context,
	db *gorp.DB,
	k EncryptionKey,
	dataKeyKeys ...string,
) error {
	outer, err := newAEAD(k)
	if err != nil {
		return err
	}
	keys := append([]string{dataKeyName}, dataKeyKeys...)
	return db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := tx.Delete(ctx, []byte(resetAllowedKey)); err != nil {
			return err
		}
		mismatch := false
		for _, key := range keys {
			ok, err := opens(tx, outer, []byte(key))
			if err != nil {
				return err
			}
			mismatch = mismatch || !ok
		}
		if !mismatch {
			return nil
		}
		for _, key := range keys {
			if err := tx.Delete(ctx, []byte(key)); err != nil {
				return err
			}
		}
		return tx.Set(ctx, []byte(resetPendingKey), []byte{1})
	})
}

// opens returns false when outer cannot decrypt the data key at dataKeyKey. A missing
// data key opens.
func opens(r kv.Reader, outer cipher.AEAD, dataKeyKey []byte) (bool, error) {
	sealed, closer, err := r.Get(dataKeyKey)
	if errors.Is(err, query.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	_, openErr := outer.Open(nil, nil, sealed, dataKeyKey)
	if err = closer.Close(); err != nil {
		return false, err
	}
	return openErr == nil, nil
}

// ResetPending reports whether a reset that ResetEncryptionKey started has not
// finished.
func ResetPending(r kv.Reader) (bool, error) { return isMarked(r, resetPendingKey) }

// isMarked reports whether r holds a value at key.
func isMarked(r kv.Reader, key string) (bool, error) {
	_, closer, err := r.Get([]byte(key))
	if errors.Is(err, query.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, closer.Close()
}

// FinishReset ends the reset that ResetEncryptionKey started.
func FinishReset(ctx context.Context, tx gorp.Tx) error {
	return tx.Delete(ctx, []byte(resetPendingKey))
}

// ClearValues clears the value of each stored secret and keeps its record, so each
// entry that names the secret stays valid. A read of a cleared secret fails until its
// value is set again.
func (w Writer) ClearValues(ctx context.Context) error {
	now := w.now()
	return w.table.NewUpdate().
		Change(func(_ gorp.Context, s *Secret) *Secret {
			stored, ok := s.Variant.(StoredSecret)
			if !ok || len(stored.Value) == 0 {
				return s
			}
			stored.Value = nil
			stored.Updated = now
			s.Variant = stored
			return s
		}).
		Exec(ctx, w.tx)
}
