package gorp_test

import (
	"testing"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/types"
)

type orcEntry struct {
	ID   int32
	Data string
}

func (e orcEntry) GorpKey() int32 { return e.ID }

func (e orcEntry) EncodeOrc(w *orc.Writer) error {
	w.Int32(e.ID)
	w.String(e.Data)
	return nil
}

func (e *orcEntry) DecodeOrc(r *orc.Reader) error {
	var err error
	if e.ID, err = r.Int32(); err != nil {
		return err
	}
	e.Data, err = r.String()
	return err
}

type namedEntry struct{ ID int32 }

func (namedEntry) CustomTypeName() string { return "named" }

func orcDB() *gorp.DB {
	return gorp.Wrap(memkv.New(), gorp.WithCodec(
		encoding.NewDecodeFallbackCodec(orc.Codec, msgpack.Codec),
	))
}

func TestProbeNames(t *testing.T) {
	t.Logf("value name %q", types.Name[orcEntry]())
	t.Logf("pointer name %q", types.Name[*orcEntry]())
	func() {
		defer func() { t.Logf("custom nil pointer recover: %v", recover()) }()
		t.Logf("custom pointer name %q", types.Name[*namedEntry]())
	}()
}

func TestProbeOrcPointer(t *testing.T) {
	db := orcDB()
	defer db.Close()
	es := []*orcEntry{{ID: 1, Data: "a"}}
	if err := gorp.NewCreate[int32, *orcEntry]().Entries(&es).Exec(t.Context(), db); err != nil {
		t.Fatalf("create: %v", err)
	}
	var r *orcEntry
	err := gorp.NewRetrieve[int32, *orcEntry]().
		Where(gorp.MatchKeys[int32, *orcEntry](1)).Entry(&r).Exec(t.Context(), db)
	t.Logf("retrieve pointer via orc: err=%v r=%v", err, r)
	var v orcEntry
	err = gorp.NewRetrieve[int32, orcEntry]().
		Where(gorp.MatchKeys[int32, orcEntry](1)).Entry(&v).Exec(t.Context(), db)
	t.Logf("retrieve value from pointer-written table: err=%v v=%v", err, v)
}

func orcBenchDB[E gorp.Entry[int32]](b *testing.B, mk func(orcEntry) E) *gorp.DB {
	db := orcDB()
	b.Cleanup(func() { _ = db.Close() })
	es := make([]E, 1000)
	for i := range es {
		es[i] = mk(orcEntry{ID: int32(i), Data: "data-" + string(rune('a'+i%26))})
	}
	if err := gorp.NewCreate[int32, E]().Entries(&es).Exec(b.Context(), db); err != nil {
		b.Fatal(err)
	}
	return db
}

func benchByKey[E gorp.Entry[int32]](b *testing.B, mk func(orcEntry) E) {
	db := orcBenchDB(b, mk)
	t, err := gorp.OpenTable(b.Context(), gorp.TableConfig[int32, E]{DB: db})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		var r E
		if err := t.NewRetrieve().Where(gorp.MatchKeys[int32, E](500)).
			Entry(&r).Exec(b.Context(), db); err != nil {
			b.Fatal(err)
		}
	}
}

func benchScan[E gorp.Entry[int32]](b *testing.B, mk func(orcEntry) E) {
	db := orcBenchDB(b, mk)
	t, err := gorp.OpenTable(b.Context(), gorp.TableConfig[int32, E]{DB: db})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		var r []E
		if err := t.NewRetrieve().Entries(&r).Exec(b.Context(), db); err != nil || len(r) != 1000 {
			b.Fatal(err, len(r))
		}
	}
}

func benchCreate[E gorp.Entry[int32]](b *testing.B, mk func(orcEntry) E) {
	db := orcDB()
	b.Cleanup(func() { _ = db.Close() })
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		es := make([]E, 100)
		for j := range es {
			es[j] = mk(orcEntry{ID: int32(i*100 + j), Data: "data"})
		}
		if err := gorp.NewCreate[int32, E]().Entries(&es).Exec(b.Context(), db); err != nil {
			b.Fatal(err)
		}
		i++
	}
}

func val(e orcEntry) orcEntry  { return e }
func ptr(e orcEntry) *orcEntry { return &e }

func BenchmarkProbeByKeyValue(b *testing.B)   { benchByKey(b, val) }
func BenchmarkProbeByKeyPointer(b *testing.B) { benchByKey(b, ptr) }
func BenchmarkProbeScanValue(b *testing.B)    { benchScan(b, val) }
func BenchmarkProbeScanPointer(b *testing.B)  { benchScan(b, ptr) }
func BenchmarkProbeCreateValue(b *testing.B)  { benchCreate(b, val) }
func BenchmarkProbeCreatePointer(b *testing.B) {
	benchCreate(b, ptr)
}

func BenchmarkProbeScanPointerCopy(b *testing.B) {
	db := orcBenchDB(b, ptr)
	t, err := gorp.OpenTable(b.Context(), gorp.TableConfig[int32, *orcEntry]{DB: db})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		var r []*orcEntry
		if err := t.NewRetrieve().Entries(&r).Exec(b.Context(), db); err != nil {
			b.Fatal(err)
		}
		out := make([]orcEntry, len(r))
		for i, e := range r {
			out[i] = *e
		}
	}
}
