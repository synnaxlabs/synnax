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
	"bytes"
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

// Rehasher stores a new hash of a secret that a login checked against an older hash.
type Rehasher[K gorp.Key, E gorp.Entry[K]] struct {
	// Table holds the entries whose hashes change.
	Table *gorp.Table[K, E]
	// Hash returns the location of the hash in an entry.
	Hash func(E) *[]byte
	// Gone is the error that Rehash returns when no entry has the key.
	Gone error
}

// Rehash stores hash in the entry with key in tx, unless the hash of the entry is no
// longer checked. It returns Gone when no entry has the key, as when the entry was
// deleted after the check. A *gorp.DB as tx runs the read and the write in one
// transaction.
func (r Rehasher[K, E]) Rehash(
	ctx context.Context,
	tx gorp.Tx,
	key K,
	checked, hash []byte,
) error {
	err := r.Table.NewUpdate().
		Where(gorp.MatchKeys[K, E](key)).
		Change(func(_ gorp.Context, e E) E {
			if h := r.Hash(e); bytes.Equal(*h, checked) {
				*h = hash
			}
			return e
		}).
		Exec(ctx, tx)
	if errors.Is(err, query.ErrNotFound) {
		return r.Gone
	}
	return err
}
