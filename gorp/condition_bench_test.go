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
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cockroachdb/pebble/v2"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/kv/pebblekv"
	"github.com/synnaxlabs/x/testutil/memkv"
)

type commitEntry struct {
	ID   int64
	Data string
}

func (e commitEntry) GorpKey() int64 { return e.ID }

type commitMode int

const (
	plainCommit commitMode = iota
	lockedCommit
	conditionCommit
	requireCommit
)

func (m commitMode) String() string {
	return [...]string{"plain", "lock", "condition", "require"}[m]
}

func openCommitKV(b *testing.B, store string) kv.DB {
	if store == "mem" {
		return memkv.New()
	}
	logger := pebblekv.NewNoopLogger()
	p, err := pebble.Open(b.TempDir(), &pebble.Options{Logger: logger})
	if err != nil {
		b.Fatal(err)
	}
	return pebblekv.Wrap(p, pebblekv.Config{Logger: logger})
}

// BenchmarkCommit measures the throughput and latency of commits of one new entry, by
// store, commit mode, and the number of concurrent committers. ns/op is wall time per
// commit across all committers, so it is the inverse of throughput. Modes: plain has no
// condition; lock holds a second mutex across the apply and the WAL sync; condition
// adds
// one condition to lock; require checks one condition under the DB lock alone.
func BenchmarkCommit(b *testing.B) {
	for _, store := range []string{"mem", "disk"} {
		for _, mode := range []commitMode{
			plainCommit,
			lockedCommit,
			conditionCommit,
			requireCommit,
		} {
			for _, committers := range []int{1, 8, 64} {
				name := fmt.Sprintf(
					"store=%s/mode=%s/committers=%d",
					store,
					mode,
					committers,
				)
				b.Run(
					name,
					func(b *testing.B) { benchCommit(b, store, mode, committers) },
				)
			}
		}
	}
}

func benchCommit(b *testing.B, store string, mode commitMode, committers int) {
	db := Wrap(openCommitKV(b, store), WithCodec(msgpack.Codec))
	b.Cleanup(func() {
		if err := db.Close(); err != nil {
			b.Fatal(err)
		}
	})
	db.commitLocked = mode == lockedCommit || mode == conditionCommit
	table, err := OpenTable(b.Context(), TableConfig[int64, *commitEntry]{DB: db})
	if err != nil {
		b.Fatal(err)
	}
	var (
		next      atomic.Int64
		remaining atomic.Int64
		wg        sync.WaitGroup
		failed    atomic.Value
	)
	remaining.Store(int64(b.N))
	latencies := make([][]time.Duration, committers)
	b.ReportAllocs()
	b.ResetTimer()
	for c := range committers {
		wg.Go(func() {
			lat := make([]time.Duration, 0, b.N/committers+1)
			for remaining.Add(-1) >= 0 {
				k := next.Add(1)
				start := time.Now()
				if err := db.WithTx(b.Context(), func(tx Tx) error {
					if mode == conditionCommit || mode == requireCommit {
						Require(tx, table.Absent(k))
					}
					return table.NewCreate().
						Entry(&commitEntry{ID: k, Data: "value"}).
						Exec(b.Context(), tx)
				}); err != nil {
					failed.Store(err)
					return
				}
				lat = append(lat, time.Since(start))
			}
			latencies[c] = lat
		})
	}
	wg.Wait()
	b.StopTimer()
	if err, ok := failed.Load().(error); ok {
		b.Fatal(err)
	}
	all := slices.Concat(latencies...)
	slices.Sort(all)
	if len(all) == 0 {
		return
	}
	b.ReportMetric(float64(all[len(all)/2].Nanoseconds()), "p50-ns")
	b.ReportMetric(float64(all[len(all)*99/100].Nanoseconds()), "p99-ns")
}
