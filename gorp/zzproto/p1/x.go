package x

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding/orc"
)

type T0 struct {
	Key  [16]byte
	Name string
	N    int64
	F0   int32
}

func (t T0) GorpKey() [16]byte { return t.Key }

func (t T0) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T0) DecodeOrc(r *orc.Reader) error {
	var err error
	if _, err = r.Read(t.Key[:]); err != nil {
		return err
	}
	if t.Name, err = r.String(); err != nil {
		return err
	}
	t.N, err = r.Int64()
	return err
}

func Use0(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T0]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T0]{
			gorp.NewSortedIndex[[16]byte, *T0, string]("name", func(e **T0) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T0{&T0{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T0
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T0](func(_ gorp.Context, e **T0) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T0]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T0) (*T0, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T0]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}
// 2811715251
// 1984720339
// 3089321485
