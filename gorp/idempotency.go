// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp

import (
	"context"
	"slices"

	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// IdempotencyRecord records what one create with an idempotency key made.
type IdempotencyRecord[K Key] struct {
	// Keys are the keys of the entries the create returned, in response order.
	Keys []K
	// Found are the keys among Keys of the entries that the create found and did not
	// make. It is nil when the create made every entry.
	Found []K
	// Hash is the hash of the create request.
	Hash []byte
	// CreatedAt is when the create ran.
	CreatedAt telem.TimeStamp
	// Data is what the caller stores to replay the create, such as a sealed secret
	// that the entries do not keep. It is nil when the caller stores nothing.
	Data []byte
}

// storedIdempotencyRecord is the stored form of an IdempotencyRecord. Keys hold the
// canonical text of each key, so SweepIdempotency decodes a record of any table.
type storedIdempotencyRecord struct {
	Keys      []string `msgpack:"keys"`
	Found     []string `msgpack:"found,omitempty"`
	Hash      []byte   `msgpack:"hash"`
	CreatedAt int64    `msgpack:"created_at"`
	Data      []byte   `msgpack:"data,omitempty"`
}

// IdempotencyIndex maps a scope and an idempotency key to the record of the create that
// carried them. Each table has one, which Table.Idempotency returns. Its records are
// outside every scan of the table's entries.
type IdempotencyIndex[K Key] struct{ typeName string }

// Idempotency returns the idempotency index of the table.
func (t *Table[K, E]) Idempotency() IdempotencyIndex[K] {
	return IdempotencyIndex[K]{typeName: t.typeName}
}

var errEmptyIdempotencyKey = errors.New("[gorp] - idempotency key is empty")

// Get returns the record of scope and k, read through snap. It returns
// query.ErrNotFound when there is none.
func (i IdempotencyIndex[K]) Get(
	snap Snapshot,
	scope, k string,
) (rec IdempotencyRecord[K], err error) {
	if k == "" {
		return rec, errEmptyIdempotencyKey
	}
	checkForNilTx("IdempotencyIndex.Get", snap)
	b, closer, err := snap.Get(key.Idempotency(i.typeName, scope, k))
	if err != nil {
		return rec, err
	}
	var stored storedIdempotencyRecord
	err = msgpack.Unmarshal(b, &stored)
	if err = errors.Combine(err, closer.Close()); err != nil {
		return rec, err
	}
	keys, err := parseKeys[K](stored.Keys)
	if err != nil {
		return rec, err
	}
	var found []K
	if len(stored.Found) > 0 {
		if found, err = parseKeys[K](stored.Found); err != nil {
			return rec, err
		}
	}
	return IdempotencyRecord[K]{
		Keys:      keys,
		Found:     found,
		Hash:      stored.Hash,
		CreatedAt: telem.TimeStamp(stored.CreatedAt),
		Data:      stored.Data,
	}, nil
}

// Set writes the record of scope and k in tx, replacing any record of the same scope
// and key. Write it in the transaction of the create, so the two commit together.
func (i IdempotencyIndex[K]) Set(
	ctx context.Context,
	tx Tx,
	scope, k string,
	rec IdempotencyRecord[K],
) error {
	if k == "" {
		return errEmptyIdempotencyKey
	}
	checkForNilTx("IdempotencyIndex.Set", tx)
	stored := storedIdempotencyRecord{
		Keys:      formatKeys(rec.Keys),
		Hash:      rec.Hash,
		CreatedAt: int64(rec.CreatedAt),
		Data:      rec.Data,
	}
	if len(rec.Found) > 0 {
		stored.Found = formatKeys(rec.Found)
	}
	return put(ctx, tx, key.Idempotency(i.typeName, scope, k), stored)
}

func parseKeys[K Key](texts []string) ([]K, error) {
	keys := make([]K, len(texts))
	for j, t := range texts {
		var err error
		if keys[j], err = key.Parse[K](t); err != nil {
			return nil, err
		}
	}
	return keys, nil
}

func formatKeys[K Key](keys []K) []string {
	texts := make([]string, len(keys))
	for j, k := range keys {
		texts[j] = key.Format(k)
	}
	return texts
}

func put(ctx context.Context, tx Tx, k []byte, stored storedIdempotencyRecord) error {
	b, err := msgpack.Marshal(stored)
	if err != nil {
		return err
	}
	return tx.Set(ctx, k, b)
}

// clearData removes, in tx, the data of each record whose create made one of keys.
func (i IdempotencyIndex[K]) clearData(ctx context.Context, tx Tx, keys []K) error {
	if len(keys) == 0 {
		return nil
	}
	formatted := make(set.Set[string], len(keys))
	for _, k := range keys {
		formatted.Add(key.Format(k))
	}
	it, err := tx.OpenIterator(
		kv.IterPrefix([]byte(key.IdempotencyPrefix + i.typeName + "\x00")),
	)
	if err != nil {
		return err
	}
	type cleared struct {
		key    []byte
		record storedIdempotencyRecord
	}
	var toClear []cleared
	for it.First(); it.Valid(); it.Next() {
		var stored storedIdempotencyRecord
		if err = msgpack.Unmarshal(it.Value(), &stored); err != nil {
			return errors.Combine(err, it.Close())
		}
		if len(stored.Data) == 0 {
			continue
		}
		if slices.ContainsFunc(stored.Keys, formatted.Contains) {
			stored.Data = nil
			toClear = append(toClear, cleared{
				key:    append([]byte(nil), it.Key()...),
				record: stored,
			})
		}
	}
	if err = errors.Combine(it.Error(), it.Close()); err != nil {
		return err
	}
	for _, c := range toClear {
		if err = put(ctx, tx, c.key, c.record); err != nil {
			return err
		}
	}
	return nil
}

// SweepIdempotency deletes, in tx, the idempotency records of every table created
// before before. It returns the number of records it deleted.
func SweepIdempotency(
	ctx context.Context,
	tx Tx,
	before telem.TimeStamp,
) (deleted int, err error) {
	checkForNilTx("SweepIdempotency", tx)
	it, err := tx.OpenIterator(kv.IterPrefix([]byte(key.IdempotencyPrefix)))
	if err != nil {
		return 0, err
	}
	var expired [][]byte
	for it.First(); it.Valid(); it.Next() {
		var stored struct {
			CreatedAt int64 `msgpack:"created_at"`
		}
		if err = msgpack.Unmarshal(it.Value(), &stored); err != nil {
			return 0, errors.Combine(err, it.Close())
		}
		if telem.TimeStamp(stored.CreatedAt) < before {
			expired = append(expired, append([]byte(nil), it.Key()...))
		}
	}
	if err = errors.Combine(it.Error(), it.Close()); err != nil {
		return 0, err
	}
	for _, k := range expired {
		if err = tx.Delete(ctx, k); err != nil {
			return 0, err
		}
	}
	return len(expired), nil
}
