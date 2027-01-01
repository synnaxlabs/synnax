// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp_test

import (
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv/pebblekv"
	. "github.com/synnaxlabs/x/kv/pebblekv/testutil"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/testutil"
)

// orcEntry is an entry that the Orc codec encodes in 39 bytes, plus the length of its
// Description.
type orcEntry struct {
	Key         int32
	Group       int32
	Score       int64
	Name        string
	Description string
}

func (e orcEntry) GorpKey() int32 { return e.Key }

func (e orcEntry) EncodeOrc(w *orc.Writer) error {
	w.Int32(e.Key)
	w.Int32(e.Group)
	w.Int64(e.Score)
	w.String(e.Name)
	w.String(e.Description)
	return nil
}

func (e *orcEntry) DecodeOrc(r *orc.Reader) (err error) {
	if e.Key, err = r.Int32(); err != nil {
		return err
	}
	if e.Group, err = r.Int32(); err != nil {
		return err
	}
	if e.Score, err = r.Int64(); err != nil {
		return err
	}
	if e.Name, err = r.String(); err != nil {
		return err
	}
	e.Description, err = r.String()
	return err
}

// orcSizes are the entry sizes the benchmarks run with: about 40 B and about 1 kB.
var orcSizes = []struct {
	name        string
	description int
}{{"small", 0}, {"large", 960}}

// orcTableSize is the number of entries in the table that the reads run against.
const orcTableSize = 10_000

func orcName(i int) string { return fmt.Sprintf("entry-%06d", i) }

func makeOrcEntries(start, n, description int) []orcEntry {
	entries := make([]orcEntry, n)
	for i := range entries {
		k := start + i
		entries[i] = orcEntry{
			Key:         int32(k),
			Group:       int32(k % 10),
			Score:       int64(k),
			Name:        orcName(k),
			Description: strings.Repeat("d", description),
		}
	}
	return entries
}

func orcKeys(start, n int) []int32 {
	keys := make([]int32, n)
	for i := range keys {
		keys[i] = int32(start + i)
	}
	return keys
}

// orcTable is a table of orcEntry with a lookup index on Name and a sorted index on
// Score, on a DB that uses the default Orc codec.
type orcTable struct {
	db    *gorp.DB
	table *gorp.Table[int32, *orcEntry]
	name  *gorp.LookupIndex[int32, *orcEntry, string]
	score *gorp.SortedIndex[int32, *orcEntry, int64]
}

// openOrcDB opens a DB with the default codec that holds n entries, and runs it until
// the benchmark ends.
func openOrcDB(b *testing.B, n, description int) *gorp.DB {
	b.Helper()
	db, _ := openOrcStore(b, n, description)
	return db
}

// openOrcStore is openOrcDB that also returns the in-memory Pebble store under the DB,
// which has the Core's options.
func openOrcStore(b *testing.B, n, description int) (*gorp.DB, *pebble.DB) {
	b.Helper()
	logger := NewNoopLogger()
	// The Core's in-memory cache size.
	cache := pebble.NewCache(int64(256 * telem.Megabyte))
	store, err := pebble.Open("", pebblekv.Options(vfs.NewMem(), cache, logger))
	if err != nil {
		cache.Unref()
		b.Fatal(err)
	}
	db := gorp.Wrap(pebblekv.Wrap(store, pebblekv.Config{Logger: logger}))
	stop := testutil.GoRun(b.Context(), db.Run)
	b.Cleanup(func() {
		if err := errors.Join(stop(), db.Close()); err != nil {
			b.Error(err)
		}
		cache.Unref()
	})
	for start := 0; start < n; start += orcTableSize {
		entries := lo.ToSlicePtr(
			makeOrcEntries(start, min(orcTableSize, n-start), description),
		)
		if err := gorp.NewCreate[int32, *orcEntry]().
			Entries(&entries).Exec(b.Context(), db); err != nil {
			b.Fatal(err)
		}
	}
	return db, store
}

// settleOrcStore flushes and compacts store, then waits until Pebble has no background
// work, so that no flush, compaction, or cleanup runs while the timer runs.
func settleOrcStore(ctx context.Context, store *pebble.DB) error {
	if err := store.Flush(); err != nil {
		return err
	}
	if err := store.Compact(ctx, []byte{}, []byte{0xff}, false); err != nil {
		return err
	}
	// Pebble has no public wait for file cleanup and table stats, so this uses its
	// test-only hook and its metrics.
	store.TestOnlyWaitForCleaning()
	for {
		m := store.Metrics()
		if m.Table.PendingStatsCollectionCount == 0 &&
			m.Compact.NumInProgress == 0 &&
			m.Flush.NumInProgress == 0 {
			return nil
		}
		runtime.Gosched()
	}
}

// loadOrcTable opens an orcTable on db and waits for its indexes to load.
func loadOrcTable(b *testing.B, db *gorp.DB) *orcTable {
	b.Helper()
	t := &orcTable{
		db: db,
		name: gorp.NewLookupIndex(
			"name", func(e *orcEntry) string { return e.Name },
		),
		score: gorp.NewSortedIndex(
			"score", func(e *orcEntry) int64 { return e.Score },
		),
	}
	var err error
	if t.table, err = gorp.OpenTable(b.Context(), gorp.TableConfig[int32, *orcEntry]{
		DB:      db,
		Indexes: []gorp.Index[int32, *orcEntry]{t.name, t.score},
	}); err != nil {
		b.Fatal(err)
	}
	var e orcEntry
	if err = gorp.BindValue(
		t.table.NewRetrieve().Where(t.name.Filter(orcName(0))),
		&e,
	).Exec(b.Context(), db); err != nil && !errors.Is(err, query.ErrNotFound) {
		b.Fatal(err)
	}
	return t
}

// openOrcTable is loadOrcTable with a close when the benchmark ends.
func openOrcTable(b *testing.B, db *gorp.DB) *orcTable {
	b.Helper()
	t := loadOrcTable(b, db)
	b.Cleanup(func() {
		if err := t.table.Close(); err != nil {
			b.Error(err)
		}
	})
	return t
}

// BenchmarkOrcTable measures the queries of a Gorp table over the Orc codec, with small
// and large entries. Each read runs against a table of 10,000 entries.
func BenchmarkOrcTable(b *testing.B) {
	for _, size := range orcSizes {
		b.Run("size="+size.name, func(b *testing.B) {
			b.Run("read", func(b *testing.B) { benchOrcReads(b, size.description) })
			b.Run("write", func(b *testing.B) { benchOrcWrites(b, size.description) })
			b.Run("migrate/n=10000", func(b *testing.B) {
				benchOrcMigrate(
					b,
					size.description,
					migrate.NewEntry[int32, int32, orcEntry, orcEntry](
						"bench",
						func(_ context.Context, e orcEntry) (orcEntry, error) {
							e.Group = (e.Group + 1) % 10
							return e, nil
						},
					),
				)
			})
			b.Run("codec/n=10000", func(b *testing.B) {
				benchOrcMigrate(
					b,
					size.description,
					migrate.Codec[int32, orcEntry]("bench"),
				)
			})
			b.Run("open/n=100000", func(b *testing.B) {
				benchOrcOpen(b, size.description)
			})
		})
	}
}

// benchOrc runs f in a sub-benchmark named name, and fails it when f returns an error.
func benchOrc(b *testing.B, name string, f func(ctx context.Context) error) {
	b.Helper()
	b.Run(name, func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if err := f(b.Context()); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// orcEntries runs r and returns an error unless it returns n entries.
func orcEntries(
	ctx context.Context,
	t *orcTable,
	r gorp.Retrieve[int32, *orcEntry],
	n int,
) error {
	var out []orcEntry
	if err := gorp.BindValues(r, &out).Exec(ctx, t.db); err != nil {
		return err
	}
	if len(out) != n {
		return errors.Newf("expected %d entries, got %d", n, len(out))
	}
	return nil
}

// orcCount counts r and returns an error unless it counts n entries.
func orcCount(
	ctx context.Context,
	t *orcTable,
	r gorp.Retrieve[int32, *orcEntry],
	n int,
) error {
	c, err := r.Count(ctx, t.db)
	if err != nil {
		return err
	}
	if c != n {
		return errors.Newf("expected a count of %d, got %d", n, c)
	}
	return nil
}

func benchOrcReads(b *testing.B, description int) {
	b.Helper()
	small := openOrcTable(b, openOrcDB(b, 100, description))
	t := openOrcTable(b, openOrcDB(b, orcTableSize, description))
	benchOrcKeyReads(b, t, small)
	benchOrcIndexReads(b, t)
	benchOrcValueReads(b, t.db)
}

// benchOrcValueReads measures reads of one entry of a pointer table into a value, as a
// generated Entry reads them.
func benchOrcValueReads(b *testing.B, db *gorp.DB) {
	b.Helper()
	name := gorp.NewLookupIndex(
		"name", func(e *orcEntry) string { return e.Name },
	)
	table, err := gorp.OpenTable(b.Context(), gorp.TableConfig[int32, *orcEntry]{
		DB:      db,
		Indexes: []gorp.Index[int32, *orcEntry]{name},
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := table.Close(); err != nil {
			b.Error(err)
		}
	})
	middle := orcTableSize / 2
	benchOrc(b, "value/keys=1", func(ctx context.Context) error {
		var e orcEntry
		return gorp.BindValue(
			table.NewRetrieve().Where(gorp.MatchKeys[int32, *orcEntry](int32(middle))),
			&e,
		).Exec(ctx, db)
	})
	benchOrc(b, "value/lookup", func(ctx context.Context) error {
		var e orcEntry
		return gorp.BindValue(
			table.NewRetrieve().Where(name.Filter(orcName(middle))),
			&e,
		).Exec(ctx, db)
	})
}

// benchOrcKeyReads measures reads by key and scans of t and small.
func benchOrcKeyReads(b *testing.B, t, small *orcTable) {
	b.Helper()
	keys := orcKeys(0, orcTableSize)
	middle := orcTableSize / 2
	match := gorp.MatchKeys[int32, *orcEntry]
	benchOrc(b, "keys=1", func(ctx context.Context) error {
		var e orcEntry
		return gorp.BindValue(t.table.NewRetrieve().Where(match(keys[middle])), &e).
			Exec(ctx, t.db)
	})
	for _, n := range []int{100, orcTableSize} {
		benchOrc(b, "keys="+strconv.Itoa(n), func(ctx context.Context) error {
			return orcEntries(
				ctx,
				t,
				t.table.NewRetrieve().Where(match(keys[:n]...)),
				n,
			)
		})
	}
	benchOrc(b, "scan/n=100", func(ctx context.Context) error {
		return orcEntries(ctx, small, small.table.NewRetrieve(), 100)
	})
	benchOrc(b, "scan/n=10000", func(ctx context.Context) error {
		return orcEntries(ctx, t, t.table.NewRetrieve(), orcTableSize)
	})
	benchOrc(b, "filter/n=10000", func(ctx context.Context) error {
		return orcEntries(ctx, t, t.table.NewRetrieve().Where(gorp.Match(
			func(_ gorp.Context, e *orcEntry) (bool, error) { return e.Group == 0, nil },
		)), orcTableSize/10)
	})
}

// benchOrcIndexReads measures index reads, counts, and exists on t.
func benchOrcIndexReads(b *testing.B, t *orcTable) {
	b.Helper()
	keys := orcKeys(0, orcTableSize)
	middle := orcTableSize / 2
	match := gorp.MatchKeys[int32, *orcEntry]
	benchOrc(b, "lookup", func(ctx context.Context) error {
		return orcEntries(
			ctx, t, t.table.NewRetrieve().Where(t.name.Filter(orcName(middle))), 1,
		)
	})
	benchOrc(b, "sorted/n=100", func(ctx context.Context) error {
		return orcEntries(ctx, t, t.table.NewRetrieve().Where(t.score.FilterRange(
			&gorp.Bound[int64]{Value: int64(middle)},
			&gorp.Bound[int64]{Value: int64(middle + 100), Exclusive: true},
		)), 100)
	})
	benchOrc(b, "ordered/limit=10", func(ctx context.Context) error {
		return orcEntries(ctx, t, t.table.NewRetrieve().
			OrderBy(t.score.Ordered(gorp.DirectionDesc)).Limit(10), 10)
	})
	benchOrc(b, "count/keys=100", func(ctx context.Context) error {
		return orcCount(ctx, t, t.table.NewRetrieve().Where(match(keys[:100]...)), 100)
	})
	benchOrc(b, "count/n=10000", func(ctx context.Context) error {
		return orcCount(ctx, t, t.table.NewRetrieve(), orcTableSize)
	})
	benchOrc(b, "exists/keys=1", func(ctx context.Context) error {
		ok, err := t.table.NewRetrieve().Where(match(keys[middle])).Exists(ctx, t.db)
		if err == nil && !ok {
			err = errors.New("expected the entry to exist")
		}
		return err
	})
}

// orcWindow is the number of entries that a create or delete benchmark writes before it
// resets its table with the timer stopped.
const orcWindow = 10_000

// orcWarmWindows is the number of windows or migrations that a benchmark writes before
// the timer starts.
const orcWarmWindows = 8

// createOrc creates entries in t, through Entry when there is one.
func createOrc(ctx context.Context, t *orcTable, entries []*orcEntry) error {
	q := t.table.NewCreate()
	if len(entries) == 1 {
		q = q.Entry(entries[0])
	} else {
		q = q.Entries(&entries)
	}
	return q.Exec(ctx, t.db)
}

// deleteOrc deletes the entries of t with keys.
func deleteOrc(ctx context.Context, t *orcTable, keys []int32) error {
	return t.table.NewDelete().
		Where(gorp.MatchKeys[int32, *orcEntry](keys...)).
		Exec(ctx, t.db)
}

func benchOrcWrites(b *testing.B, description int) {
	b.Helper()
	window := lo.ToSlicePtr(makeOrcEntries(0, orcWindow, description))
	windowKeys := orcKeys(0, orcWindow)
	for _, n := range []int{1, 1000} {
		b.Run(fmt.Sprintf("create/n=%d", n), func(b *testing.B) {
			db, store := openOrcStore(b, 0, description)
			t := openOrcTable(b, db)
			benchOrcWindow(b, store, n, func(ctx context.Context, c int) error {
				return createOrc(ctx, t, window[c*n:(c+1)*n])
			}, func(ctx context.Context) error {
				return createOrc(ctx, t, window)
			}, func(ctx context.Context) error {
				return deleteOrc(ctx, t, windowKeys)
			})
		})
		b.Run(fmt.Sprintf("update/n=%d", n), func(b *testing.B) {
			benchOrcUpdate(b, windowKeys[:n], description)
		})
		b.Run(fmt.Sprintf("delete/n=%d", n), func(b *testing.B) {
			db, store := openOrcStore(b, orcWindow, description)
			t := openOrcTable(b, db)
			benchOrcWindow(b, store, n, func(ctx context.Context, c int) error {
				return deleteOrc(ctx, t, windowKeys[c*n:(c+1)*n])
			}, func(ctx context.Context) error {
				return deleteOrc(ctx, t, windowKeys)
			}, func(ctx context.Context) error {
				return createOrc(ctx, t, window)
			})
		})
	}
}

// benchOrcWindow runs write on chunk c of n entries of the window in each op. Each time
// the ops reach the end of the window, it stops the timer, runs reset, and settles
// store. Before the timer starts, it runs fill, which writes the whole window, and then
// reset, orcWarmWindows times: Pebble grows the memtable over the first windows, and
// until it is larger than a window, a window fills it and flushes while the timer runs.
func benchOrcWindow(
	b *testing.B,
	store *pebble.DB,
	n int,
	write func(ctx context.Context, c int) error,
	fill func(ctx context.Context) error,
	reset func(ctx context.Context) error,
) {
	b.Helper()
	settle := func(ctx context.Context) error {
		if err := reset(ctx); err != nil {
			return err
		}
		return settleOrcStore(ctx, store)
	}
	if err := settleOrcStore(b.Context(), store); err != nil {
		b.Fatal(err)
	}
	for range orcWarmWindows {
		if err := fill(b.Context()); err != nil {
			b.Fatal(err)
		}
		if err := settle(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
	chunks := orcWindow / n
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		c := i % chunks
		if c == 0 && i > 0 {
			b.StopTimer()
			if err := settle(b.Context()); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
		}
		if err := write(b.Context(), c); err != nil {
			b.Fatal(err)
		}
	}
}

// benchOrcUpdate updates the entries with keys in a table of 10,000.
func benchOrcUpdate(b *testing.B, keys []int32, description int) {
	b.Helper()
	t := openOrcTable(b, openOrcDB(b, orcTableSize, description))
	b.ReportAllocs()
	for b.Loop() {
		if err := t.table.NewUpdate().
			Where(gorp.MatchKeys[int32, *orcEntry](keys...)).
			Change(func(_ gorp.Context, e *orcEntry) *orcEntry {
				e.Group = (e.Group + 1) % 10
				return e
			}).
			Exec(b.Context(), t.db); err != nil {
			b.Fatal(err)
		}
	}
}

// benchOrcMigrate runs and commits m, a typed migration that rewrites each entry of a
// table of 10,000, and settles the store with the timer stopped after each run.
func benchOrcMigrate(b *testing.B, description int, m gorp.Migration) {
	b.Helper()
	db, store := openOrcStore(b, orcTableSize, description)
	run := func() {
		if err := db.WithTx(b.Context(), func(tx gorp.Tx) error {
			return m.Run(b.Context(), tx, alamos.Instrumentation{})
		}); err != nil {
			b.Fatal(err)
		}
	}
	settle := func() {
		if err := settleOrcStore(b.Context(), store); err != nil {
			b.Fatal(err)
		}
	}
	for range orcWarmWindows {
		run()
		settle()
	}
	b.ReportAllocs()
	for b.Loop() {
		run()
		b.StopTimer()
		settle()
		b.StartTimer()
	}
}

// benchOrcOpen opens the table over 100,000 entries, waits for its indexes to load, and
// closes it.
func benchOrcOpen(b *testing.B, description int) {
	b.Helper()
	db := openOrcDB(b, 100_000, description)
	b.ReportAllocs()
	for b.Loop() {
		if err := loadOrcTable(b, db).table.Close(); err != nil {
			b.Fatal(err)
		}
	}
}
