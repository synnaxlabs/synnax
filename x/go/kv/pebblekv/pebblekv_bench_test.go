// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pebblekv_test

import (
	"context"
	"testing"

	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/x/kv/pebblekv"
	. "github.com/synnaxlabs/x/kv/pebblekv/testutil"
)

func BenchmarkCommit(b *testing.B) {
	logger := NewNoopLogger()
	base, err := pebble.Open("", &pebble.Options{FS: vfs.NewMem(), Logger: logger})
	if err != nil {
		b.Fatal(err)
	}
	db := pebblekv.Wrap(base, pebblekv.Config{Logger: logger})
	b.Cleanup(func() {
		if err := db.Close(); err != nil {
			b.Error(err)
		}
	})
	ctx := context.Background()
	key, value := []byte("key"), []byte("value")
	b.ReportAllocs()
	for b.Loop() {
		tx := db.OpenTx()
		if err := tx.Set(ctx, key, value); err != nil {
			b.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			b.Fatal(err)
		}
		if err := tx.Close(); err != nil {
			b.Fatal(err)
		}
	}
}
