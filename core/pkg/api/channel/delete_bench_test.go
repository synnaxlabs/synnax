// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"testing"

	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/x/errors"
)

// BenchmarkDelete measures the delete route for one channel and for a page of 100, each
// channel held by three schematics. Each run deletes in a transaction that it then
// discards, so the storage delete at commit never runs.
func BenchmarkDelete(b *testing.B) {
	ctx := b.Context()
	db, layer := openBenchLayer(b)
	svc := openBenchService(b, db, layer)
	keys := createUsedChannels(b, db, layer)
	run := func(b *testing.B, req apichannel.DeleteRequest) {
		b.Helper()
		b.ReportAllocs()
		for range b.N {
			tx := db.OpenTx()
			_, err := svc.Delete(ctx, tx, req)
			if err = errors.Join(err, tx.Close()); err != nil {
				b.Fatalf("failed to delete: %v", err)
			}
		}
	}
	b.Run("one", func(b *testing.B) {
		run(b, apichannel.DeleteRequest{Keys: keys[:1]})
	})
	b.Run("page", func(b *testing.B) {
		run(b, apichannel.DeleteRequest{Keys: keys})
	})
}
