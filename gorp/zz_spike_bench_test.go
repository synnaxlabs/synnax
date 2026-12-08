package gorp_test

import (
	"testing"

	"github.com/synnaxlabs/gorp"
)

func spikePopulatePtr(b *testing.B, db *gorp.DB, n int) {
	vals := makeBenchEntries(n)
	ptrs := make([]*benchEntry, n)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := gorp.NewCreate[int32, *benchEntry]().Entries(&ptrs).Exec(
		b.Context(), db,
	); err != nil {
		b.Fatal(err)
	}
}

func BenchmarkSpikeRetrieveByKeyValue(b *testing.B) {
	t, db := openBenchTable[int32, benchEntry](b)
	populateEntries(b, db, 1000)
	keys := []int32{500}
	b.ReportAllocs()
	for b.Loop() {
		var r benchEntry
		if err := t.NewRetrieve().Where(gorp.MatchKeys[int32, benchEntry](keys...)).
			Entry(&r).Exec(b.Context(), db); err != nil || r.ID != 500 {
			b.Fatal(err, r)
		}
	}
}

func BenchmarkSpikeRetrieveByKeyPointer(b *testing.B) {
	t, db := openBenchTable[int32, *benchEntry](b)
	spikePopulatePtr(b, db, 1000)
	keys := []int32{500}
	b.ReportAllocs()
	for b.Loop() {
		var r *benchEntry
		if err := t.NewRetrieve().Where(gorp.MatchKeys[int32, *benchEntry](keys...)).
			Entry(&r).Exec(b.Context(), db); err != nil || r == nil || r.ID != 500 {
			b.Fatal(err, r)
		}
	}
}

func BenchmarkSpikeCreateValue(b *testing.B) {
	db := setupBenchDB(b)
	src := makeBenchEntries(100)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		e := make([]benchEntry, len(src))
		for j := range e {
			e[j] = benchEntry{ID: int32(i*100 + j + 1), Data: src[j].Data}
		}
		if err := gorp.NewCreate[int32, benchEntry]().Entries(&e).
			Exec(b.Context(), db); err != nil {
			b.Fatal(err)
		}
		i++
	}
}

func BenchmarkSpikeCreatePointer(b *testing.B) {
	db := setupBenchDB(b)
	src := makeBenchEntries(100)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		e := make([]*benchEntry, len(src))
		for j := range e {
			e[j] = &benchEntry{ID: int32(i*100 + j + 1), Data: src[j].Data}
		}
		if err := gorp.NewCreate[int32, *benchEntry]().Entries(&e).
			Exec(b.Context(), db); err != nil {
			b.Fatal(err)
		}
		i++
	}
}
