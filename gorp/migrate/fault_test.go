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

var errExhausted = errors.New("iterator failed after the last row")

// exhaustFailDB is a kv.DB whose iterators over prefix report errExhausted once they
// pass the last row.
type exhaustFailDB struct {
	kv.DB
	prefix []byte
}

func (d exhaustFailDB) OpenTx() kv.Tx {
	return exhaustFailTx{Tx: d.DB.OpenTx(), prefix: d.prefix}
}

func (d exhaustFailDB) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	return exhaustFailTx{Tx: d.DB, prefix: d.prefix}.OpenIterator(opts)
}

type exhaustFailTx struct {
	kv.Tx
	prefix []byte
}

func (t exhaustFailTx) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	iter, err := t.Tx.OpenIterator(opts)
	if err != nil || !bytes.HasPrefix(opts.LowerBound, t.prefix) {
		return iter, err
	}
	return exhaustFailIterator{Iterator: iter}, nil
}

type exhaustFailIterator struct{ kv.Iterator }

func (i exhaustFailIterator) Error() error {
	if !i.Valid() {
		return errExhausted
	}
	return i.Iterator.Error()
}

var _ = Describe("Iterator errors", func() {
	DescribeTable("Should return an iterator error that comes after the last row",
		func(
			ctx SpecContext,
			migration gorp.Migration,
			legacy bool,
		) {
			kvs := memkv.New()
			prefix := []byte("gorp.entryV1")
			if legacy {
				prefix = MustSucceed(key.LegacyPrefix("entryV1"))
				SetPreV54Row(
					ctx,
					kvs,
					"entryV1",
					int32(1),
					&entryV1{ID: 1, Data: "one"},
				)
			}
			db := gorp.Wrap(
				exhaustFailDB{DB: kvs, prefix: prefix},
				gorp.WithCodec(msgpack.Codec),
			)
			defer func() { Expect(db.Close()).To(Succeed()) }()
			if !legacy {
				Expect(gorp.WrapWriter[int32, *entryV1](db).
					Set(ctx, &entryV1{ID: 1, Data: "one"})).To(Succeed())
			}
			Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         db,
				Namespace:  testNamespace,
				Migrations: []gorp.Migration{migration},
			})).To(MatchError(errExhausted))
			Expect(gorp.Applied(db, testNamespace, migration.Key())).To(BeFalse())
		},
		Entry("NewEntry", migrate.NewEntry(
			"entry_iterator_error",
			func(_ context.Context, old entryV1) (entryV1, error) { return old, nil },
		), false),
		Entry("Codec", migrate.Codec[int32, entryV1]("codec_iterator_error"), false),
		Entry(
			"NormalizeKeys",
			migrate.NormalizeKeys[int32, entryV1]("entryV1"),
			true,
		),
	)
})
