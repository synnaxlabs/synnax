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
	"slices"
	"testing"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/internal/key"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// BenchmarkNormalizeKeys moves 10,000 rows from the pre-v0.54 key format in a
// transaction that it does not commit, so each run finds the same rows.
func BenchmarkNormalizeKeys(b *testing.B) {
	db := gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec))
	b.Cleanup(func() {
		if err := db.Close(); err != nil {
			b.Error(err)
		}
	})
	prefix, err := key.LegacyPrefix("entryV1")
	if err != nil {
		b.Fatal(err)
	}
	for i := range int32(10_000) {
		k, err := msgpack.Codec.Encode(i)
		if err != nil {
			b.Fatal(err)
		}
		v, err := msgpack.Codec.Encode(entryV1{ID: i, Data: "legacy"})
		if err != nil {
			b.Fatal(err)
		}
		if err = db.Set(b.Context(), slices.Concat(prefix, k), v); err != nil {
			b.Fatal(err)
		}
	}
	m := migrate.NormalizeKeys[int32, entryV1]("entryV1")
	b.ReportAllocs()
	for b.Loop() {
		tx := db.OpenTx()
		err := m.Run(b.Context(), tx, alamos.Instrumentation{})
		if err = errors.Join(err, tx.Close()); err != nil {
			b.Fatal(err)
		}
	}
}
