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
	"strconv"
	"testing"

	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/gorp/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/testutil"
)

// indexBenchEntry is a small entry with two indexable fields and one
// orderable field. The shape mirrors what production tables look like:
// a numeric primary key, a string lookup field, and an int64 sort field.
// Category is a low-cardinality field used by the composition benchmarks
// so that intersection / union have meaningful selectivity to measure.
type indexBenchEntry struct {
	ID       int32
	Name     string
	Category string
	Score    int64
}

func (e indexBenchEntry) GorpKey() int32 { return e.ID }

// indexBenchCategoryCount caps Category cardinality so each value matches
// roughly N/16 entries — wide enough that intersect/union do real work but
// narrow enough that the result fits comfortably in cache.
const indexBenchCategoryCount = 16

func makeIndexBenchEntries(n int) []*indexBenchEntry {
	entries := make([]*indexBenchEntry, n)
	for i := range entries {
		entries[i] = &indexBenchEntry{
			ID:       int32(i),
			Name:     "name-" + strconv.Itoa(i),
			Category: "cat-" + strconv.Itoa(i%indexBenchCategoryCount),
			Score:    int64(i),
		}
	}
	return entries
}

// indexSizes spans tables small enough to fit in cache to tables large enough for a
// scan and an index to differ asymptotically.
var indexSizes = []int{100, 1_000, 10_000, 100_000}

// BenchmarkLookupSetup measures the cost of opening a Table with a LookupIndex
// index registered, populating it from N pre-existing entries, and tearing
// it down. This is the cold-start path for every Service that owns a lookup
// index.
func BenchmarkLookupSetup(b *testing.B) {
	for _, size := range indexSizes {
		b.Run(fmt.Sprintf("n=%d", size), func(b *testing.B) {
			db := seedBenchDB(b, size)
			ctx := context.Background()
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				nameIdx := gorp.NewLookupIndex(
					"name", func(e *indexBenchEntry) string { return e.Name },
				)
				table, err := gorp.OpenTable(
					ctx,
					gorp.TableConfig[int32, *indexBenchEntry]{
						DB:      db,
						Indexes: []gorp.Index[int32, *indexBenchEntry]{nameIdx},
					},
				)
				if err != nil {
					b.Fatal(err)
				}
				if err := table.Close(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkLookupQueryViaIndex compares an index-backed exact-match query
// against a full-table scan via gorp.Match. Indexed should be O(1)-ish
// regardless of N; the scan grows linearly.
func BenchmarkLookupQueryViaIndex(b *testing.B) {
	for _, size := range indexSizes {
		b.Run(fmt.Sprintf("n=%d", size), func(b *testing.B) {
			db := seedBenchDB(b, size)
			ctx := context.Background()
			nameIdx := gorp.NewLookupIndex(
				"name", func(e *indexBenchEntry) string { return e.Name },
			)
			table := openIndexBenchTable(b, ctx, db, nameIdx)
			target := "name-" + strconv.Itoa(size/2)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				var out []indexBenchEntry
				if err := gorp.BindValues(
					table.NewRetrieve().
						Where(nameIdx.Filter(target)),
					&out,
				).Exec(ctx, db); err != nil {
					b.Fatal(err)
				}
				if len(out) != 1 {
					b.Fatalf("expected 1 result, got %d", len(out))
				}
			}
		})
	}
}

// BenchmarkLookupQueryViaScan is the baseline: same query as
// BenchmarkLookupQueryViaIndex but routed through gorp.Match instead of an
// index. Used to quantify how much the index actually buys us.
func BenchmarkLookupQueryViaScan(b *testing.B) {
	for _, size := range indexSizes {
		b.Run(fmt.Sprintf("n=%d", size), func(b *testing.B) {
			db := seedBenchDB(b, size)
			ctx := context.Background()
			table := openIndexBenchTable(b, ctx, db)
			target := "name-" + strconv.Itoa(size/2)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				var out []indexBenchEntry
				if err := gorp.BindValues(
					table.NewRetrieve().
						Where(gorp.Match(func(_ gorp.Context, e *indexBenchEntry) (bool, error) {
							return e.Name == target, nil
						})),
					&out,
				).Exec(ctx, db); err != nil {
					b.Fatal(err)
				}
				if len(out) != 1 {
					b.Fatalf("expected 1 result, got %d", len(out))
				}
			}
		})
	}
}

// BenchmarkLookupUpdate measures the cost of one create in a table whose LookupIndex
// holds N entries. Every channel rename and user update takes this path.
func BenchmarkLookupUpdate(b *testing.B) {
	for _, size := range indexSizes {
		b.Run(fmt.Sprintf("n=%d", size), func(b *testing.B) {
			db := seedBenchDB(b, size)
			ctx := context.Background()
			nameIdx := gorp.NewLookupIndex(
				"name", func(e *indexBenchEntry) string { return e.Name },
			)
			openIndexBenchTable(b, ctx, db, nameIdx)
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				e := &indexBenchEntry{
					ID:    int32(size + i),
					Name:  "new-" + strconv.Itoa(i),
					Score: int64(size + i),
				}
				if err := gorp.NewCreate[int32, *indexBenchEntry]().
					Entry(e).Exec(ctx, db); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkTableCreate creates one entry per op through a Table with one index of each
// kind, so allocs/op shows what the index adds to a write.
func BenchmarkTableCreate(b *testing.B) {
	for _, tc := range []struct {
		kind    string
		indexes func() []gorp.Index[int32, *indexBenchEntry]
	}{
		{"none", func() []gorp.Index[int32, *indexBenchEntry] { return nil }},
		{"lookup", func() []gorp.Index[int32, *indexBenchEntry] {
			return []gorp.Index[int32, *indexBenchEntry]{gorp.NewLookupIndex(
				"name", func(e *indexBenchEntry) string { return e.Name },
			)}
		}},
		{"sorted", func() []gorp.Index[int32, *indexBenchEntry] {
			return []gorp.Index[int32, *indexBenchEntry]{gorp.NewSortedIndex(
				"score", func(e *indexBenchEntry) int64 { return e.Score },
			)}
		}},
		{"search", func() []gorp.Index[int32, *indexBenchEntry] {
			return []gorp.Index[int32, *indexBenchEntry]{gorp.NewSearchIndex(
				"name", func(e *indexBenchEntry) []string { return []string{e.Name} },
			)}
		}},
		{"unique", func() []gorp.Index[int32, *indexBenchEntry] {
			return []gorp.Index[int32, *indexBenchEntry]{gorp.NewUniqueIndex(
				"name",
				"name",
				func(e *indexBenchEntry) (string, bool) { return e.Name, true },
			)}
		}},
	} {
		b.Run("index="+tc.kind, func(b *testing.B) {
			db := openBenchDB(b)
			ctx := context.Background()
			table := openIndexBenchTable(b, ctx, db, tc.indexes()...)
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				e := &indexBenchEntry{
					ID:    int32(i),
					Name:  "new-" + strconv.Itoa(i),
					Score: int64(i),
				}
				if err := table.NewCreate().Entry(e).Exec(ctx, db); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkSearchStage stages 1,000 creates on a table whose search index holds no
// secondary text, and searches them in the same transaction.
func BenchmarkSearchStage(b *testing.B) {
	db := openBenchDB(b)
	ctx := context.Background()
	idx := gorp.NewSearchIndex(
		"search", func(e *indexBenchEntry) []string { return []string{e.Name} },
	)
	table := openIndexBenchTable(b, ctx, db, idx)
	entries := makeIndexBenchEntries(1000)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		tx := db.OpenTx()
		if err := table.NewCreate().Entries(&entries).Exec(ctx, tx); err != nil {
			b.Fatal(err)
		}
		if _, err := idx.Search(
			ctx, tx, search.Query[int32]{Term: "name", Limit: 10},
		); err != nil {
			b.Fatal(err)
		}
		if err := tx.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkSortedSetup is the cold-start path for a SortedIndex index. Asserts
// that bulk-load + sort-once is O(N log N), not O(N²) per insert. Without
// the bulk-load optimization, n=100000 would take many seconds.
func BenchmarkSortedSetup(b *testing.B) {
	for _, size := range indexSizes {
		b.Run(fmt.Sprintf("n=%d", size), func(b *testing.B) {
			db := seedBenchDB(b, size)
			ctx := context.Background()
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				scoreIdx := gorp.NewSortedIndex(
					"score", func(e *indexBenchEntry) int64 { return e.Score },
				)
				table, err := gorp.OpenTable(
					ctx,
					gorp.TableConfig[int32, *indexBenchEntry]{
						DB:      db,
						Indexes: []gorp.Index[int32, *indexBenchEntry]{scoreIdx},
					},
				)
				if err != nil {
					b.Fatal(err)
				}
				if err := table.Close(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkSortedUpdate measures the cost of one create in a table whose SortedIndex
// holds N entries. The new entries land in the middle of the score range, which forces
// the worst-case slice shift in sortedStorage.put.
func BenchmarkSortedUpdate(b *testing.B) {
	for _, size := range indexSizes {
		b.Run(fmt.Sprintf("n=%d", size), func(b *testing.B) {
			db := seedBenchDB(b, size)
			ctx := context.Background()
			scoreIdx := gorp.NewSortedIndex(
				"score", func(e *indexBenchEntry) int64 { return e.Score },
			)
			openIndexBenchTable(b, ctx, db, scoreIdx)
			midScore := int64(size / 2)
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				e := &indexBenchEntry{
					ID:    int32(size + i),
					Name:  "new-" + strconv.Itoa(i),
					Score: midScore,
				}
				if err := gorp.NewCreate[int32, *indexBenchEntry]().
					Entry(e).Exec(ctx, db); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// openBenchDB opens a DB and runs it until the benchmark ends.
func openBenchDB(b *testing.B) *gorp.DB {
	b.Helper()
	db := OpenGorpMsgpackDB()
	stop := testutil.GoRun(b.Context(), db.Run)
	b.Cleanup(func() {
		if err := errors.Join(stop(), db.Close()); err != nil {
			b.Error(err)
		}
	})
	return db
}

// seedBenchDB opens a DB that holds size entries and runs it until the benchmark ends.
func seedBenchDB(b *testing.B, size int) *gorp.DB {
	b.Helper()
	db := openBenchDB(b)
	entries := makeIndexBenchEntries(size)
	if err := gorp.NewCreate[int32, *indexBenchEntry]().
		Entries(&entries).Exec(context.Background(), db); err != nil {
		b.Fatal(err)
	}
	return db
}

// openIndexBenchTable opens a table on db with indexes and closes it when the benchmark
// ends.
func openIndexBenchTable(
	b *testing.B,
	ctx context.Context,
	db *gorp.DB,
	indexes ...gorp.Index[int32, *indexBenchEntry],
) *gorp.Table[int32, *indexBenchEntry] {
	b.Helper()
	table, err := gorp.OpenTable(ctx, gorp.TableConfig[int32, *indexBenchEntry]{
		DB:      db,
		Indexes: indexes,
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := table.Close(); err != nil {
			b.Error(err)
		}
	})
	return table
}

// compositionFixture spins up a Table with two LookupIndex indexes (name +
// category) populated from N entries and returns the table plus the indexes
// for use by composition benchmarks.
func compositionFixture(b *testing.B, size int) (
	*gorp.DB,
	*gorp.Table[int32, *indexBenchEntry],
	*gorp.LookupIndex[int32, *indexBenchEntry, string],
	*gorp.LookupIndex[int32, *indexBenchEntry, string],
) {
	b.Helper()
	db := seedBenchDB(b, size)
	ctx := context.Background()
	nameIdx := gorp.NewLookupIndex(
		"name", func(e *indexBenchEntry) string { return e.Name },
	)
	categoryIdx := gorp.NewLookupIndex(
		"category", func(e *indexBenchEntry) string { return e.Category },
	)
	table := openIndexBenchTable(b, ctx, db, nameIdx, categoryIdx)
	return db, table, nameIdx, categoryIdx
}

// BenchmarkComposeAndIndexed measures Where(And(IndexA, IndexB)) where one
// child is a narrow name lookup (1 entry) and the other is a wider category
// lookup (~N/16 entries). The intersection should walk the smaller side via
// the slices.SortFunc-by-Keys-length step in intersectKeys, so the per-call
// cost stays bounded by the narrow side regardless of N.
func BenchmarkComposeAndIndexed(b *testing.B) {
	for _, size := range indexSizes {
		b.Run(fmt.Sprintf("n=%d", size), func(b *testing.B) {
			db, table, nameIdx, categoryIdx := compositionFixture(b, size)
			ctx := context.Background()
			targetName := "name-" + strconv.Itoa(size/2)
			targetCat := "cat-" + strconv.Itoa((size/2)%indexBenchCategoryCount)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				var out []indexBenchEntry
				if err := gorp.BindValues(
					table.NewRetrieve().
						Where(gorp.And(
							nameIdx.Filter(targetName),
							categoryIdx.Filter(targetCat),
						)),
					&out,
				).Exec(ctx, db); err != nil {
					b.Fatal(err)
				}
				if len(out) != 1 {
					b.Fatalf("expected 1 result, got %d", len(out))
				}
			}
		})
	}
}

// BenchmarkComposeAndScan is the baseline for BenchmarkComposeAndIndexed:
// same logical query but routed through gorp.Match closures so it falls
// through to a full table scan. The gap to the indexed version measures the
// real-world payoff of intersectKeys' membership-probe path.
func BenchmarkComposeAndScan(b *testing.B) {
	for _, size := range indexSizes {
		b.Run(fmt.Sprintf("n=%d", size), func(b *testing.B) {
			db := seedBenchDB(b, size)
			ctx := context.Background()
			table := openIndexBenchTable(b, ctx, db)
			targetName := "name-" + strconv.Itoa(size/2)
			targetCat := "cat-" + strconv.Itoa((size/2)%indexBenchCategoryCount)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				var out []indexBenchEntry
				if err := gorp.BindValues(
					table.NewRetrieve().
						Where(gorp.And(
							gorp.Match(
								func(_ gorp.Context, e *indexBenchEntry) (bool, error) {
									return e.Name == targetName, nil
								},
							),
							gorp.Match(
								func(_ gorp.Context, e *indexBenchEntry) (bool, error) {
									return e.Category == targetCat, nil
								},
							),
						)),
					&out,
				).Exec(ctx, db); err != nil {
					b.Fatal(err)
				}
				if len(out) != 1 {
					b.Fatalf("expected 1 result, got %d", len(out))
				}
			}
		})
	}
}

// BenchmarkComposeOrIndexed measures Where(Or(IndexA, IndexB)) over two
// narrow name lookups. unionKeys must dedupe across children via the typed
// membership probes; if dedupe fell back to a linear scan or any-boxing,
// per-call cost would scale with N.
func BenchmarkComposeOrIndexed(b *testing.B) {
	for _, size := range indexSizes {
		b.Run(fmt.Sprintf("n=%d", size), func(b *testing.B) {
			db, table, nameIdx, _ := compositionFixture(b, size)
			ctx := context.Background()
			targetA := "name-" + strconv.Itoa(size/4)
			targetB := "name-" + strconv.Itoa((3*size)/4)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				var out []indexBenchEntry
				if err := gorp.BindValues(
					table.NewRetrieve().
						Where(gorp.Or(
							nameIdx.Filter(targetA),
							nameIdx.Filter(targetB),
						)),
					&out,
				).Exec(ctx, db); err != nil {
					b.Fatal(err)
				}
				if len(out) != 2 {
					b.Fatalf("expected 2 results, got %d", len(out))
				}
			}
		})
	}
}

// BenchmarkComposeOrIndexedShared mirrors BenchmarkComposeOrIndexed but
// constructs the Or filter once outside the loop. That isolates the per-
// Exec cost the resolver path pays now that Or materializes children
// fresh on every call (instead of mutating shared captured state).
func BenchmarkComposeOrIndexedShared(b *testing.B) {
	for _, size := range indexSizes {
		b.Run(fmt.Sprintf("n=%d", size), func(b *testing.B) {
			db, table, nameIdx, _ := compositionFixture(b, size)
			ctx := context.Background()
			targetA := "name-" + strconv.Itoa(size/4)
			targetB := "name-" + strconv.Itoa((3*size)/4)
			shared := gorp.Or(
				nameIdx.Filter(targetA),
				nameIdx.Filter(targetB),
			)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				var out []indexBenchEntry
				if err := gorp.BindValues(
					table.NewRetrieve().
						Where(shared),
					&out,
				).Exec(ctx, db); err != nil {
					b.Fatal(err)
				}
				if len(out) != 2 {
					b.Fatalf("expected 2 results, got %d", len(out))
				}
			}
		})
	}
}

// BenchmarkComposeNestedAnd measures an outer And that probes the keys of an inner And.
func BenchmarkComposeNestedAnd(b *testing.B) {
	for _, size := range indexSizes {
		b.Run(fmt.Sprintf("n=%d", size), func(b *testing.B) {
			db, table, nameIdx, categoryIdx := compositionFixture(b, size)
			ctx := context.Background()
			targetName := "name-" + strconv.Itoa(size/2)
			targetCat := "cat-" + strconv.Itoa((size/2)%indexBenchCategoryCount)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				inner := gorp.And(
					nameIdx.Filter(targetName),
					categoryIdx.Filter(targetCat),
				)
				outer := gorp.And(inner, nameIdx.Filter(targetName))
				var out []indexBenchEntry
				if err := gorp.BindValues(
					table.NewRetrieve().
						Where(outer),
					&out,
				).Exec(ctx, db); err != nil {
					b.Fatal(err)
				}
				if len(out) != 1 {
					b.Fatalf("expected 1 result, got %d", len(out))
				}
			}
		})
	}
}

type dependentsBenchHolder struct {
	Key     int32
	Targets []int32
}

func (h dependentsBenchHolder) GorpKey() int32 { return h.Key }

// dependentsBenchRefs is the number of references that point at the target table, the
// count a channel has across its holder tables.
const dependentsBenchRefs = 30

// newDependentsBenchRefs returns dependentsBenchRefs weak references to the target
// table. Holder h holds its targets through reference h % dependentsBenchRefs.
func newDependentsBenchRefs() []gorp.Reference[int32, *dependentsBenchHolder] {
	refs := make([]gorp.Reference[int32, *dependentsBenchHolder], dependentsBenchRefs)
	for i := range refs {
		ref := int32(i)
		refs[i] = gorp.NewKeyReference(
			gorp.KeyReferenceConfig[int32, *dependentsBenchHolder, int32]{
				Name:     "targets_" + strconv.Itoa(i),
				Table:    "target",
				OnDelete: gorp.Weak,
				Kind:     gorp.Use,
				Targets: func(h *dependentsBenchHolder) []int32 {
					if h.Key%dependentsBenchRefs != ref {
						return nil
					}
					return h.Targets
				},
			},
		)
	}
	return refs
}

// openDependentsBench opens an empty target table and a holder table with 3 holders for
// each of n targets, which dependentsBenchRefs weak references point at.
func openDependentsBench(
	b *testing.B,
	n int,
) (
	*gorp.DB,
	*gorp.Table[int32, *benchEntry],
	*gorp.Table[int32, *dependentsBenchHolder],
) {
	b.Helper()
	db := openBenchDB(b)
	ctx := b.Context()
	targets, err := gorp.OpenTable(ctx, gorp.TableConfig[int32, *benchEntry]{
		DB:     db,
		Name:   "target",
		Issued: func(int32) bool { return true },
	})
	if err != nil {
		b.Fatal(err)
	}
	holderTable, err := gorp.OpenTable(
		ctx,
		gorp.TableConfig[int32, *dependentsBenchHolder]{
			DB:         db,
			Name:       "holder",
			References: newDependentsBenchRefs(),
		},
	)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := errors.Join(holderTable.Close(), targets.Close()); err != nil {
			b.Error(err)
		}
	})
	held := make([]*dependentsBenchHolder, 3*n)
	for i := range held {
		held[i] = &dependentsBenchHolder{Key: int32(i), Targets: []int32{int32(i % n)}}
	}
	if err = holderTable.NewCreate().Entries(&held).Exec(ctx, db); err != nil {
		b.Fatal(err)
	}
	return db, targets, holderTable
}

// BenchmarkDependents measures Dependents for a page of 100 targets that
// dependentsBenchRefs weak references point at. Each target has 3 holders, and each
// holder holds through one reference. Compare it against
// BenchmarkRetrieveByKeys/int32_key/n=100.
func BenchmarkDependents(b *testing.B) {
	const pageSize = 100
	db, targets, _ := openDependentsBench(b, pageSize)
	ctx := b.Context()
	page := make([]int32, pageSize)
	for k := range page {
		page[k] = int32(k)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := targets.DependentsEach(ctx, db, page); err != nil {
			b.Fatal(err)
		}
	}
}

// searchFixture opens a Table with a SearchIndex over the names of size entries, with
// their categories as secondary text when weighted.
func searchFixture(b *testing.B, size int, weighted bool) (
	*gorp.DB,
	*gorp.Table[int32, *indexBenchEntry],
	*gorp.SearchIndex[int32, *indexBenchEntry],
) {
	b.Helper()
	db := seedBenchDB(b, size)
	ctx := context.Background()
	name := func(e *indexBenchEntry) []string { return []string{e.Name} }
	idx := gorp.NewSearchIndex("name", name)
	if weighted {
		idx = gorp.NewWeightedSearchIndex(
			"name",
			name,
			func(e *indexBenchEntry) []string { return []string{e.Category} },
		)
	}
	return db, openIndexBenchTable(b, ctx, db, idx), idx
}

// BenchmarkSearchFilter measures a search filter alone and beside a filter that reads
// each entry, against which the search checks its full matches, on a plain and a
// weighted index.
func BenchmarkSearchFilter(b *testing.B) {
	for _, bc := range []struct {
		size     int
		weighted bool
	}{{1_000, false}, {1_000, true}, {10_000, false}, {10_000, true}} {
		kind, size := "plain", bc.size
		if bc.weighted {
			kind = "weighted"
		}
		b.Run(fmt.Sprintf("n=%d/%s", size, kind), func(b *testing.B) {
			db, table, idx := searchFixture(b, size, bc.weighted)
			ctx := context.Background()
			term := "name-" + strconv.Itoa(size/2)
			even := gorp.Match(func(_ gorp.Context, e *indexBenchEntry) (bool, error) {
				return e.Score%2 == 0, nil
			})
			for _, tc := range []struct {
				name   string
				filter func() gorp.Filter[int32, *indexBenchEntry]
			}{
				{"alone", func() gorp.Filter[int32, *indexBenchEntry] {
					return idx.Filter(term)
				}},
				{"record sibling", func() gorp.Filter[int32, *indexBenchEntry] {
					return gorp.And(idx.Filter(term), even)
				}},
			} {
				b.Run(tc.name, func(b *testing.B) {
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						var out []indexBenchEntry
						if err := gorp.BindValues(
							table.NewRetrieve().
								Where(tc.filter()),
							&out,
						).Exec(ctx, db); err != nil {
							b.Fatal(err)
						}
						if len(out) == 0 {
							b.Fatal("expected a match")
						}
					}
				})
			}
		})
	}
}

// BenchmarkFilterReferenced measures a retrieve of the targets that some holder holds,
// and of those that none holds, at 100,000 targets and 300,000 links spread over
// dependentsBenchRefs references. A quarter of the targets have no holder.
func BenchmarkFilterReferenced(b *testing.B) {
	db, targets := openReferencedBench(b, 100_000)
	one := gorp.MatchKeys[int32, *benchEntry](1)
	used := targets.FilterReferenced(true, 0)
	unused := targets.FilterReferenced(false, 0)
	for _, tc := range []struct {
		name   string
		filter gorp.Filter[int32, *benchEntry]
		want   int
	}{
		{"all", gorp.Filter[int32, *benchEntry]{}, 100_000},
		{"referenced=true", used, 75_000},
		{"referenced=false", unused, 25_000},
		{"key", one, 1},
		{"key-used", gorp.And(one, used), 1},
		{"hot", gorp.And(used, gorp.MatchKeys[int32, *benchEntry](0)), 1},
		{"key-used-miss", gorp.And(one, unused), 0},
		{"key-unused", gorp.And(gorp.MatchKeys[int32, *benchEntry](99_999), unused), 1},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var found []benchEntry
			b.ReportAllocs()
			for b.Loop() {
				found = found[:0]
				if err := gorp.BindValues(
					targets.NewRetrieve().Where(tc.filter),
					&found,
				).Exec(b.Context(), db); err != nil {
					b.Fatal(err)
				}
				if len(found) != tc.want {
					b.Fatalf("got %d records, want %d", len(found), tc.want)
				}
			}
		})
	}
}

// openReferencedBench returns a DB and its target table of n entries, of which the
// first 3n/4 have holders. All n holders link to target zero.
func openReferencedBench(
	b *testing.B,
	n int,
) (*gorp.DB, *gorp.Table[int32, *benchEntry]) {
	b.Helper()
	db := openBenchDB(b)
	ctx := b.Context()
	targets, err := gorp.OpenTable(ctx, gorp.TableConfig[int32, *benchEntry]{
		DB:     db,
		Name:   "target",
		Issued: func(int32) bool { return true },
	})
	if err != nil {
		b.Fatal(err)
	}
	holderTable, err := gorp.OpenTable(
		ctx,
		gorp.TableConfig[int32, *dependentsBenchHolder]{
			DB:         db,
			Name:       "holder",
			References: newDependentsBenchRefs(),
		},
	)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := errors.Join(holderTable.Close(), targets.Close()); err != nil {
			b.Error(err)
		}
	})
	entries := make([]*benchEntry, n)
	for i := range entries {
		entries[i] = &benchEntry{ID: int32(i), Data: "target-" + strconv.Itoa(i)}
	}
	if err = targets.NewCreate().Entries(&entries).Exec(ctx, db); err != nil {
		b.Fatal(err)
	}
	held := int32(3 * n / 4)
	holders := make([]*dependentsBenchHolder, n)
	for i := range holders {
		k := int32(i)
		holders[i] = &dependentsBenchHolder{
			Key:     k,
			Targets: []int32{1 + k%(held-1), 1 + (k+1)%(held-1), 0},
		}
	}
	if err = holderTable.NewCreate().Entries(&holders).Exec(ctx, db); err != nil {
		b.Fatal(err)
	}
	return db, targets
}
