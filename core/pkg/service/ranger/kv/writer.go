// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kv

import (
	"context"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, changes, and deletes key-value pairs.
type Writer struct {
	tx         gorp.Tx
	table      *gorp.Table[string, *Pair]
	dispatcher actions.Dispatcher[string, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// Create creates the pairs. When a pair with the same range and key exists, it returns
// a validation error at the position and the key field of the refused pair. After the
// transaction commits, Create broadcasts a create action for each pair.
func (w Writer) Create(ctx context.Context, pairs ...Pair) error {
	if err := w.table.NewCreate().
		Exclusive().
		Entries(new(lo.ToSlicePtr(pairs))).
		Exec(ctx, w.tx); err != nil {
		return keyTaken(err, pairs)
	}
	for _, p := range pairs {
		w.dispatcher.Attach(w.tx, p.GorpKey(), NewCreateAction(CreatePayload{Pair: p}))
	}
	return nil
}

// keyTaken returns err as a validation error at the key of the pair of the request that
// exists when err is a clash of keys, and returns err unchanged otherwise.
func keyTaken(err error, pairs []Pair) error {
	clash, ok := errors.AsType[gorp.ExistsError](err)
	if !ok {
		return err
	}
	i := slices.IndexFunc(pairs, func(p Pair) bool {
		return gorp.FormatKey(p.GorpKey()) == clash.Holder.Key
	})
	if i < 0 {
		return err
	}
	return validate.PathedError(
		validate.WithCause(err, "%s already exists on the range", pairs[i].Key),
		strconv.Itoa(i),
		"key",
	)
}

// Apply applies acts to the pair with the given Gorp key and attaches them to the
// transaction of w.
func (w Writer) Apply(ctx context.Context, key string, acts ...Action) error {
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[string, *Pair](key)).
		ChangeErr(func(_ gorp.Context, p *Pair) (*Pair, error) {
			next, err := Reduce(*p, acts...)
			if err != nil {
				return nil, err
			}
			return &next, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, acts...)
	return nil
}

// Delete deletes a key-value pair from the specified range. Delete is
// idempotent and will not return an error if the key does not exist.
func (w Writer) Delete(ctx context.Context, rng ranger.Key, key string) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[string, *Pair](Pair{Range: rng, Key: key}.GorpKey())).
		Exec(ctx, w.tx)
}
