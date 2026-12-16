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
	"bytes"
	"context"
	"slices"

	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
)

// ErrConflict is the error of a commit whose condition no longer holds. The commit
// writes nothing.
var ErrConflict = errors.New("[gorp] - a commit condition no longer holds")

// Seen is the committed state of one key at a read: absent, or holding a value. Pass it
// to Require.
type Seen struct {
	key     []byte
	value   []byte
	present bool
}

// See returns the state of the entry with key k in snap. A read through a Tx sees the
// writes of that Tx, so read through a snapshot of committed state.
func (t *Table[K, E]) See(snap Snapshot, k K) (Seen, error) {
	return see(snap, t.encode(k))
}

// Absent returns the state of an entry with key k that does not exist.
func (t *Table[K, E]) Absent(k K) Seen {
	return Seen{key: t.encode(k)}
}

func (t *Table[K, E]) encode(k K) []byte {
	c := key.NewCodec[K](t.keyPrefix)
	return c.Encode(k)
}

func see(r kv.Reader, k []byte) (Seen, error) {
	v, closer, err := r.Get(k)
	if errors.Is(err, query.ErrNotFound) {
		return Seen{key: k}, nil
	}
	if err != nil {
		return Seen{}, err
	}
	s := Seen{key: k, value: slices.Clone(v), present: true}
	return s, closer.Close()
}

// Require makes the commit of tx fail with ErrConflict, and write nothing, unless each
// key still holds the state that seen recorded. The DB checks every condition under
// its write lock, against committed state. Call Require on the goroutine that writes
// through tx. It panics when tx is a DB.
func Require(tx Tx, seen ...Seen) {
	state := tx.txIdentity()
	if state == nil {
		panic("[gorp] - Require needs a transaction, not a DB")
	}
	state.conditions = append(state.conditions, seen...)
}

// checkConditions returns ErrConflict when a condition of t no longer holds.
func (t *tx) checkConditions() error {
	for _, c := range t.state.conditions {
		v, closer, err := t.db.DB.Get(c.key)
		present := err == nil
		if err != nil && !errors.Is(err, query.ErrNotFound) {
			return err
		}
		held := present == c.present && bytes.Equal(v, c.value)
		if present {
			if err = closer.Close(); err != nil {
				return err
			}
		}
		if !held {
			return errors.Wrapf(ErrConflict, "key %q", c.key)
		}
	}
	return nil
}

// commitApply applies the batch of t. With the prototype commit lock on, it holds the
// lock across the condition check and the apply.
func (t *tx) commitApply(ctx context.Context, opts []any) error {
	if t.db.commitLocked {
		t.db.commit.Lock()
		defer t.db.commit.Unlock()
	}
	if err := t.checkConditions(); err != nil {
		return err
	}
	return t.Tx.Commit(ctx, opts...)
}
