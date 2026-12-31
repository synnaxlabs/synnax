// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package migrate_test

import (
	"bytes"
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/gorp/migrate"
	. "github.com/synnaxlabs/gorp/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var (
	errExhausted = errors.New("iterator failed after the last row")
	errOpen      = errors.New("iterator failed to open")
	errSet       = errors.New("set failed")
	errDelete    = errors.New("delete failed")
)

// faults holds, for each fault, the key prefix that a faultDB fails on. A nil prefix
// injects no fault.
type faults struct {
	// exhausted makes an iterator report errExhausted once it passes the last row.
	exhausted []byte
	// open makes OpenIterator return errOpen.
	open []byte
	// set makes Set return errSet.
	set []byte
	// delete makes Delete return errDelete.
	delete []byte
}

func hits(prefix, k []byte) bool { return prefix != nil && bytes.HasPrefix(k, prefix) }

// faultDB is a kv.DB that injects the faults of f into itself and its transactions.
type faultDB struct {
	kv.DB
	f faults
}

func (d faultDB) OpenTx() kv.Tx { return faultTx{Tx: d.DB.OpenTx(), f: d.f} }

func (d faultDB) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	return faultTx{Tx: d.DB, f: d.f}.OpenIterator(opts)
}

func (d faultDB) Set(ctx context.Context, k, v []byte) error {
	return faultTx{Tx: d.DB, f: d.f}.Set(ctx, k, v)
}

func (d faultDB) Delete(ctx context.Context, k []byte) error {
	return faultTx{Tx: d.DB, f: d.f}.Delete(ctx, k)
}

type faultTx struct {
	kv.Tx
	f faults
}

func (t faultTx) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	if hits(t.f.open, opts.LowerBound) {
		return nil, errOpen
	}
	iter, err := t.Tx.OpenIterator(opts)
	if err != nil || !hits(t.f.exhausted, opts.LowerBound) {
		return iter, err
	}
	return exhaustFailIterator{Iterator: iter}, nil
}

func (t faultTx) Set(ctx context.Context, k, v []byte) error {
	if hits(t.f.set, k) {
		return errSet
	}
	return t.Tx.Set(ctx, k, v)
}

func (t faultTx) Delete(ctx context.Context, k []byte) error {
	if hits(t.f.delete, k) {
		return errDelete
	}
	return t.Tx.Delete(ctx, k)
}

type exhaustFailIterator struct{ kv.Iterator }

func (i exhaustFailIterator) Error() error {
	if !i.Valid() {
		return errExhausted
	}
	return i.Iterator.Error()
}

var _ = Describe("Storage faults", func() {
	var (
		tablePrefix  = []byte("gorp.entryV1")
		legacyPrefix = MustSucceed(key.LegacyPrefix("entryV1"))
		newEntry     = func() gorp.Migration {
			return migrate.NewEntry(
				"entry_fault",
				func(_ context.Context, old entryV1) (entryV1, error) {
					return old, nil
				},
			)
		}
		codec = func() gorp.Migration {
			return migrate.Codec[int32, entryV1]("codec_fault")
		}
		normalizeKeys = func() gorp.Migration {
			return migrate.NormalizeKeys[int32, entryV1]("entryV1")
		}
	)
	DescribeTable("Should return the fault and record no migration",
		func(
			ctx SpecContext,
			migration func() gorp.Migration,
			legacy bool,
			f faults,
			expected error,
		) {
			kvs := memkv.New()
			if legacy {
				SetPreV54Row(
					ctx,
					kvs,
					"entryV1",
					int32(1),
					&entryV1{ID: 1, Data: "one"},
				)
			} else {
				Expect(gorp.WrapWriter[int32, *entryV1](
					gorp.Wrap(kvs, gorp.WithCodec(msgpack.Codec)),
				).Set(ctx, &entryV1{ID: 1, Data: "one"})).To(Succeed())
			}
			db := gorp.Wrap(faultDB{DB: kvs, f: f}, gorp.WithCodec(msgpack.Codec))
			defer func() { Expect(db.Close()).To(Succeed()) }()
			m := migration()
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         db,
				Namespace:  testNamespace,
				Migrations: []gorp.Migration{m},
			})).To(MatchError(expected))
			ranAgain := false
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:        gorp.Wrap(kvs, gorp.WithCodec(msgpack.Codec)),
				Namespace: testNamespace,
				Migrations: []gorp.Migration{migrate.New(
					m.Key(),
					func(context.Context, gorp.Tx, alamos.Instrumentation) error {
						ranAgain = true
						return nil
					},
				)},
			})).To(Succeed())
			Expect(ranAgain).To(BeTrue())
		},
		Entry(
			"NewEntry: an iterator error after the last row",
			newEntry, false, faults{exhausted: tablePrefix}, errExhausted,
		),
		Entry(
			"Codec: an iterator error after the last row",
			codec, false, faults{exhausted: tablePrefix}, errExhausted,
		),
		Entry(
			"NormalizeKeys: an iterator error after the last row",
			normalizeKeys, true, faults{exhausted: legacyPrefix}, errExhausted,
		),
		Entry(
			"NewEntry: an iterator that fails to open",
			newEntry, false, faults{open: tablePrefix}, errOpen,
		),
		Entry(
			"NormalizeKeys: an iterator that fails to open",
			normalizeKeys, true, faults{open: legacyPrefix}, errOpen,
		),
		Entry(
			"NewEntry: a failed write",
			newEntry, false, faults{set: tablePrefix}, errSet,
		),
		Entry(
			"NormalizeKeys: a failed write",
			normalizeKeys, true, faults{set: tablePrefix}, errSet,
		),
		Entry(
			"NormalizeKeys: a failed delete",
			normalizeKeys, true, faults{delete: legacyPrefix}, errDelete,
		),
	)
})
