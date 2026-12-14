// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package migrate builds the migrations that a Gorp table runs when it opens. Pass them
// to gorp.TableConfig.Migrations or gorp.MigrateConfig.Migrations.
package migrate

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/gorp/internal/progress"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
)

type migration struct {
	key string
	run func(context.Context, gorp.Tx, alamos.Instrumentation) error
}

var _ gorp.Migration = migration{}

// Key implements gorp.Migration.
func (m migration) Key() string { return m.key }

// Run implements gorp.Migration.
func (m migration) Run(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
) error {
	return m.run(ctx, tx, ins)
}

// New returns a migration identified by key that runs fn against the migration's
// transaction.
func New(
	key string,
	fn func(context.Context, gorp.Tx, alamos.Instrumentation) error,
) gorp.Migration {
	return migration{key: key, run: fn}
}

// NewEntry returns a migration identified by key that decodes every entry of type I,
// transforms it to type O, and writes the result. Decoding and encoding use the DB's
// codec.
func NewEntry[
	IK, OK gorp.Key,
	I gorp.Entry[IK],
	O gorp.Entry[OK],
	PI interface {
		*I
		gorp.Entry[IK]
	},
	PO interface {
		*O
		gorp.Entry[OK]
	},
](
	key string,
	transform func(context.Context, I) (O, error),
) gorp.Migration {
	return NewInstrumentedEntry[IK, OK, I, O, PI, PO](
		key,
		func(ctx context.Context, old I, _ alamos.Instrumentation) (O, error) {
			return transform(ctx, old)
		},
	)
}

// NewInstrumentedEntry is NewEntry for a transform that reports through the runner's
// instrumentation, such as one that must log a lossy step.
func NewInstrumentedEntry[
	IK, OK gorp.Key,
	I gorp.Entry[IK],
	O gorp.Entry[OK],
	PI interface {
		*I
		gorp.Entry[IK]
	},
	PO interface {
		*O
		gorp.Entry[OK]
	},
](
	key string,
	transform func(context.Context, I, alamos.Instrumentation) (O, error),
) gorp.Migration {
	return New(
		key,
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			in, out := new(I), new(O)
			return rewrite[IK, OK](
				ctx,
				tx,
				ins,
				key,
				PI(in),
				func() { *in = *new(I) },
				func(ctx context.Context) (PO, error) {
					var err error
					*out, err = transform(ctx, *in, ins)
					return out, err
				},
			)
		},
	)
}

// Codec returns a migration identified by key that re-encodes every entry of type E
// with the DB's codec.
func Codec[
	K gorp.Key,
	E gorp.Entry[K],
	PE interface {
		*E
		gorp.Entry[K]
	},
](key string) gorp.Migration {
	return New(
		key,
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			e := new(E)
			return rewrite[K, K](
				ctx,
				tx,
				ins,
				key,
				PE(e),
				func() { *e = *new(E) },
				func(context.Context) (PE, error) { return PE(e), nil },
			)
		},
	)
}

// rewrite decodes each entry of the table of PI into in, and writes the entry that
// transform returns. reset zeroes in before each decode, since a decoder leaves an
// absent field as it was. It is generic only over pointer entries, so every typed
// migration of a key shape shares one compiled copy of it and of the Gorp writer.
func rewrite[IK, OK gorp.Key, PI gorp.Entry[IK], PO gorp.Entry[OK]](
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	migrationKey string,
	in PI,
	reset func(),
	transform func(context.Context) (PO, error),
) (err error) {
	var (
		writer = gorp.WrapWriter[OK, PO](tx)
		logger = &progress.Logger{Instrumentation: ins, Key: migrationKey}
		out    PO
	)
	iter, err := tx.OpenIterator(kv.IterPrefix(key.Prefix[PI]()))
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, iter.Close()) }()
	for iter.First(); iter.Valid(); iter.Next() {
		reset()
		if err = tx.Decode(iter.Value(), in); err != nil {
			return errors.Wrapf(err, "entry at key %x (decode)", iter.Key())
		}
		if out, err = transform(ctx); err != nil {
			return errors.Wrapf(err, "entry %v (transform)", in.GorpKey())
		}
		if err = writer.Set(ctx, out); err != nil {
			return err
		}
		logger.Increment()
	}
	return iter.Error()
}
