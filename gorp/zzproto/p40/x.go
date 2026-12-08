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

type T1 struct {
	Key  [16]byte
	Name string
	N    int64
	F1   int32
}

func (t T1) GorpKey() [16]byte { return t.Key }

func (t T1) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T1) DecodeOrc(r *orc.Reader) error {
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

func Use1(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T1]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T1]{
			gorp.NewSortedIndex[[16]byte, *T1, string]("name", func(e **T1) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T1{&T1{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T1
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T1](func(_ gorp.Context, e **T1) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T1]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T1) (*T1, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T1]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T2 struct {
	Key  [16]byte
	Name string
	N    int64
	F2   int32
}

func (t T2) GorpKey() [16]byte { return t.Key }

func (t T2) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T2) DecodeOrc(r *orc.Reader) error {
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

func Use2(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T2]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T2]{
			gorp.NewSortedIndex[[16]byte, *T2, string]("name", func(e **T2) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T2{&T2{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T2
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T2](func(_ gorp.Context, e **T2) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T2]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T2) (*T2, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T2]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T3 struct {
	Key  [16]byte
	Name string
	N    int64
	F3   int32
}

func (t T3) GorpKey() [16]byte { return t.Key }

func (t T3) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T3) DecodeOrc(r *orc.Reader) error {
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

func Use3(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T3]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T3]{
			gorp.NewSortedIndex[[16]byte, *T3, string]("name", func(e **T3) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T3{&T3{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T3
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T3](func(_ gorp.Context, e **T3) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T3]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T3) (*T3, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T3]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T4 struct {
	Key  [16]byte
	Name string
	N    int64
	F4   int32
}

func (t T4) GorpKey() [16]byte { return t.Key }

func (t T4) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T4) DecodeOrc(r *orc.Reader) error {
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

func Use4(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T4]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T4]{
			gorp.NewSortedIndex[[16]byte, *T4, string]("name", func(e **T4) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T4{&T4{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T4
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T4](func(_ gorp.Context, e **T4) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T4]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T4) (*T4, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T4]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T5 struct {
	Key  [16]byte
	Name string
	N    int64
	F5   int32
}

func (t T5) GorpKey() [16]byte { return t.Key }

func (t T5) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T5) DecodeOrc(r *orc.Reader) error {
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

func Use5(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T5]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T5]{
			gorp.NewSortedIndex[[16]byte, *T5, string]("name", func(e **T5) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T5{&T5{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T5
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T5](func(_ gorp.Context, e **T5) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T5]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T5) (*T5, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T5]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T6 struct {
	Key  [16]byte
	Name string
	N    int64
	F6   int32
}

func (t T6) GorpKey() [16]byte { return t.Key }

func (t T6) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T6) DecodeOrc(r *orc.Reader) error {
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

func Use6(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T6]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T6]{
			gorp.NewSortedIndex[[16]byte, *T6, string]("name", func(e **T6) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T6{&T6{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T6
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T6](func(_ gorp.Context, e **T6) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T6]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T6) (*T6, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T6]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T7 struct {
	Key  [16]byte
	Name string
	N    int64
	F7   int32
}

func (t T7) GorpKey() [16]byte { return t.Key }

func (t T7) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T7) DecodeOrc(r *orc.Reader) error {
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

func Use7(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T7]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T7]{
			gorp.NewSortedIndex[[16]byte, *T7, string]("name", func(e **T7) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T7{&T7{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T7
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T7](func(_ gorp.Context, e **T7) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T7]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T7) (*T7, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T7]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T8 struct {
	Key  [16]byte
	Name string
	N    int64
	F8   int32
}

func (t T8) GorpKey() [16]byte { return t.Key }

func (t T8) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T8) DecodeOrc(r *orc.Reader) error {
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

func Use8(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T8]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T8]{
			gorp.NewSortedIndex[[16]byte, *T8, string]("name", func(e **T8) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T8{&T8{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T8
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T8](func(_ gorp.Context, e **T8) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T8]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T8) (*T8, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T8]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T9 struct {
	Key  [16]byte
	Name string
	N    int64
	F9   int32
}

func (t T9) GorpKey() [16]byte { return t.Key }

func (t T9) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T9) DecodeOrc(r *orc.Reader) error {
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

func Use9(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T9]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T9]{
			gorp.NewSortedIndex[[16]byte, *T9, string]("name", func(e **T9) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T9{&T9{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T9
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T9](func(_ gorp.Context, e **T9) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T9]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T9) (*T9, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T9]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T10 struct {
	Key  [16]byte
	Name string
	N    int64
	F10  int32
}

func (t T10) GorpKey() [16]byte { return t.Key }

func (t T10) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T10) DecodeOrc(r *orc.Reader) error {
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

func Use10(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T10]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T10]{
			gorp.NewSortedIndex[[16]byte, *T10, string]("name", func(e **T10) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T10{&T10{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T10
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T10](func(_ gorp.Context, e **T10) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T10]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T10) (*T10, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T10]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T11 struct {
	Key  [16]byte
	Name string
	N    int64
	F11  int32
}

func (t T11) GorpKey() [16]byte { return t.Key }

func (t T11) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T11) DecodeOrc(r *orc.Reader) error {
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

func Use11(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T11]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T11]{
			gorp.NewSortedIndex[[16]byte, *T11, string]("name", func(e **T11) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T11{&T11{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T11
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T11](func(_ gorp.Context, e **T11) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T11]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T11) (*T11, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T11]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T12 struct {
	Key  [16]byte
	Name string
	N    int64
	F12  int32
}

func (t T12) GorpKey() [16]byte { return t.Key }

func (t T12) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T12) DecodeOrc(r *orc.Reader) error {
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

func Use12(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T12]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T12]{
			gorp.NewSortedIndex[[16]byte, *T12, string]("name", func(e **T12) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T12{&T12{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T12
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T12](func(_ gorp.Context, e **T12) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T12]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T12) (*T12, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T12]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T13 struct {
	Key  [16]byte
	Name string
	N    int64
	F13  int32
}

func (t T13) GorpKey() [16]byte { return t.Key }

func (t T13) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T13) DecodeOrc(r *orc.Reader) error {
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

func Use13(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T13]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T13]{
			gorp.NewSortedIndex[[16]byte, *T13, string]("name", func(e **T13) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T13{&T13{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T13
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T13](func(_ gorp.Context, e **T13) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T13]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T13) (*T13, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T13]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T14 struct {
	Key  [16]byte
	Name string
	N    int64
	F14  int32
}

func (t T14) GorpKey() [16]byte { return t.Key }

func (t T14) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T14) DecodeOrc(r *orc.Reader) error {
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

func Use14(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T14]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T14]{
			gorp.NewSortedIndex[[16]byte, *T14, string]("name", func(e **T14) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T14{&T14{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T14
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T14](func(_ gorp.Context, e **T14) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T14]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T14) (*T14, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T14]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T15 struct {
	Key  [16]byte
	Name string
	N    int64
	F15  int32
}

func (t T15) GorpKey() [16]byte { return t.Key }

func (t T15) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T15) DecodeOrc(r *orc.Reader) error {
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

func Use15(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T15]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T15]{
			gorp.NewSortedIndex[[16]byte, *T15, string]("name", func(e **T15) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T15{&T15{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T15
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T15](func(_ gorp.Context, e **T15) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T15]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T15) (*T15, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T15]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T16 struct {
	Key  [16]byte
	Name string
	N    int64
	F16  int32
}

func (t T16) GorpKey() [16]byte { return t.Key }

func (t T16) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T16) DecodeOrc(r *orc.Reader) error {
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

func Use16(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T16]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T16]{
			gorp.NewSortedIndex[[16]byte, *T16, string]("name", func(e **T16) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T16{&T16{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T16
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T16](func(_ gorp.Context, e **T16) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T16]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T16) (*T16, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T16]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T17 struct {
	Key  [16]byte
	Name string
	N    int64
	F17  int32
}

func (t T17) GorpKey() [16]byte { return t.Key }

func (t T17) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T17) DecodeOrc(r *orc.Reader) error {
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

func Use17(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T17]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T17]{
			gorp.NewSortedIndex[[16]byte, *T17, string]("name", func(e **T17) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T17{&T17{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T17
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T17](func(_ gorp.Context, e **T17) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T17]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T17) (*T17, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T17]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T18 struct {
	Key  [16]byte
	Name string
	N    int64
	F18  int32
}

func (t T18) GorpKey() [16]byte { return t.Key }

func (t T18) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T18) DecodeOrc(r *orc.Reader) error {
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

func Use18(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T18]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T18]{
			gorp.NewSortedIndex[[16]byte, *T18, string]("name", func(e **T18) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T18{&T18{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T18
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T18](func(_ gorp.Context, e **T18) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T18]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T18) (*T18, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T18]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T19 struct {
	Key  [16]byte
	Name string
	N    int64
	F19  int32
}

func (t T19) GorpKey() [16]byte { return t.Key }

func (t T19) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T19) DecodeOrc(r *orc.Reader) error {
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

func Use19(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T19]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T19]{
			gorp.NewSortedIndex[[16]byte, *T19, string]("name", func(e **T19) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T19{&T19{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T19
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T19](func(_ gorp.Context, e **T19) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T19]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T19) (*T19, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T19]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T20 struct {
	Key  [16]byte
	Name string
	N    int64
	F20  int32
}

func (t T20) GorpKey() [16]byte { return t.Key }

func (t T20) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T20) DecodeOrc(r *orc.Reader) error {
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

func Use20(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T20]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T20]{
			gorp.NewSortedIndex[[16]byte, *T20, string]("name", func(e **T20) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T20{&T20{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T20
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T20](func(_ gorp.Context, e **T20) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T20]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T20) (*T20, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T20]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T21 struct {
	Key  [16]byte
	Name string
	N    int64
	F21  int32
}

func (t T21) GorpKey() [16]byte { return t.Key }

func (t T21) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T21) DecodeOrc(r *orc.Reader) error {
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

func Use21(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T21]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T21]{
			gorp.NewSortedIndex[[16]byte, *T21, string]("name", func(e **T21) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T21{&T21{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T21
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T21](func(_ gorp.Context, e **T21) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T21]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T21) (*T21, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T21]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T22 struct {
	Key  [16]byte
	Name string
	N    int64
	F22  int32
}

func (t T22) GorpKey() [16]byte { return t.Key }

func (t T22) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T22) DecodeOrc(r *orc.Reader) error {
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

func Use22(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T22]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T22]{
			gorp.NewSortedIndex[[16]byte, *T22, string]("name", func(e **T22) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T22{&T22{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T22
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T22](func(_ gorp.Context, e **T22) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T22]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T22) (*T22, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T22]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T23 struct {
	Key  [16]byte
	Name string
	N    int64
	F23  int32
}

func (t T23) GorpKey() [16]byte { return t.Key }

func (t T23) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T23) DecodeOrc(r *orc.Reader) error {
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

func Use23(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T23]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T23]{
			gorp.NewSortedIndex[[16]byte, *T23, string]("name", func(e **T23) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T23{&T23{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T23
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T23](func(_ gorp.Context, e **T23) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T23]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T23) (*T23, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T23]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T24 struct {
	Key  [16]byte
	Name string
	N    int64
	F24  int32
}

func (t T24) GorpKey() [16]byte { return t.Key }

func (t T24) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T24) DecodeOrc(r *orc.Reader) error {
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

func Use24(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T24]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T24]{
			gorp.NewSortedIndex[[16]byte, *T24, string]("name", func(e **T24) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T24{&T24{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T24
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T24](func(_ gorp.Context, e **T24) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T24]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T24) (*T24, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T24]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T25 struct {
	Key  [16]byte
	Name string
	N    int64
	F25  int32
}

func (t T25) GorpKey() [16]byte { return t.Key }

func (t T25) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T25) DecodeOrc(r *orc.Reader) error {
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

func Use25(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T25]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T25]{
			gorp.NewSortedIndex[[16]byte, *T25, string]("name", func(e **T25) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T25{&T25{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T25
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T25](func(_ gorp.Context, e **T25) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T25]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T25) (*T25, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T25]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T26 struct {
	Key  [16]byte
	Name string
	N    int64
	F26  int32
}

func (t T26) GorpKey() [16]byte { return t.Key }

func (t T26) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T26) DecodeOrc(r *orc.Reader) error {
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

func Use26(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T26]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T26]{
			gorp.NewSortedIndex[[16]byte, *T26, string]("name", func(e **T26) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T26{&T26{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T26
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T26](func(_ gorp.Context, e **T26) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T26]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T26) (*T26, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T26]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T27 struct {
	Key  [16]byte
	Name string
	N    int64
	F27  int32
}

func (t T27) GorpKey() [16]byte { return t.Key }

func (t T27) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T27) DecodeOrc(r *orc.Reader) error {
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

func Use27(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T27]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T27]{
			gorp.NewSortedIndex[[16]byte, *T27, string]("name", func(e **T27) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T27{&T27{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T27
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T27](func(_ gorp.Context, e **T27) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T27]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T27) (*T27, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T27]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T28 struct {
	Key  [16]byte
	Name string
	N    int64
	F28  int32
}

func (t T28) GorpKey() [16]byte { return t.Key }

func (t T28) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T28) DecodeOrc(r *orc.Reader) error {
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

func Use28(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T28]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T28]{
			gorp.NewSortedIndex[[16]byte, *T28, string]("name", func(e **T28) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T28{&T28{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T28
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T28](func(_ gorp.Context, e **T28) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T28]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T28) (*T28, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T28]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T29 struct {
	Key  [16]byte
	Name string
	N    int64
	F29  int32
}

func (t T29) GorpKey() [16]byte { return t.Key }

func (t T29) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T29) DecodeOrc(r *orc.Reader) error {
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

func Use29(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T29]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T29]{
			gorp.NewSortedIndex[[16]byte, *T29, string]("name", func(e **T29) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T29{&T29{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T29
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T29](func(_ gorp.Context, e **T29) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T29]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T29) (*T29, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T29]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T30 struct {
	Key  [16]byte
	Name string
	N    int64
	F30  int32
}

func (t T30) GorpKey() [16]byte { return t.Key }

func (t T30) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T30) DecodeOrc(r *orc.Reader) error {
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

func Use30(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T30]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T30]{
			gorp.NewSortedIndex[[16]byte, *T30, string]("name", func(e **T30) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T30{&T30{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T30
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T30](func(_ gorp.Context, e **T30) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T30]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T30) (*T30, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T30]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T31 struct {
	Key  [16]byte
	Name string
	N    int64
	F31  int32
}

func (t T31) GorpKey() [16]byte { return t.Key }

func (t T31) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T31) DecodeOrc(r *orc.Reader) error {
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

func Use31(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T31]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T31]{
			gorp.NewSortedIndex[[16]byte, *T31, string]("name", func(e **T31) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T31{&T31{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T31
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T31](func(_ gorp.Context, e **T31) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T31]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T31) (*T31, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T31]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T32 struct {
	Key  [16]byte
	Name string
	N    int64
	F32  int32
}

func (t T32) GorpKey() [16]byte { return t.Key }

func (t T32) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T32) DecodeOrc(r *orc.Reader) error {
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

func Use32(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T32]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T32]{
			gorp.NewSortedIndex[[16]byte, *T32, string]("name", func(e **T32) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T32{&T32{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T32
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T32](func(_ gorp.Context, e **T32) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T32]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T32) (*T32, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T32]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T33 struct {
	Key  [16]byte
	Name string
	N    int64
	F33  int32
}

func (t T33) GorpKey() [16]byte { return t.Key }

func (t T33) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T33) DecodeOrc(r *orc.Reader) error {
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

func Use33(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T33]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T33]{
			gorp.NewSortedIndex[[16]byte, *T33, string]("name", func(e **T33) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T33{&T33{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T33
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T33](func(_ gorp.Context, e **T33) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T33]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T33) (*T33, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T33]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T34 struct {
	Key  [16]byte
	Name string
	N    int64
	F34  int32
}

func (t T34) GorpKey() [16]byte { return t.Key }

func (t T34) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T34) DecodeOrc(r *orc.Reader) error {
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

func Use34(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T34]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T34]{
			gorp.NewSortedIndex[[16]byte, *T34, string]("name", func(e **T34) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T34{&T34{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T34
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T34](func(_ gorp.Context, e **T34) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T34]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T34) (*T34, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T34]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T35 struct {
	Key  [16]byte
	Name string
	N    int64
	F35  int32
}

func (t T35) GorpKey() [16]byte { return t.Key }

func (t T35) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T35) DecodeOrc(r *orc.Reader) error {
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

func Use35(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T35]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T35]{
			gorp.NewSortedIndex[[16]byte, *T35, string]("name", func(e **T35) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T35{&T35{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T35
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T35](func(_ gorp.Context, e **T35) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T35]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T35) (*T35, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T35]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T36 struct {
	Key  [16]byte
	Name string
	N    int64
	F36  int32
}

func (t T36) GorpKey() [16]byte { return t.Key }

func (t T36) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T36) DecodeOrc(r *orc.Reader) error {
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

func Use36(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T36]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T36]{
			gorp.NewSortedIndex[[16]byte, *T36, string]("name", func(e **T36) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T36{&T36{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T36
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T36](func(_ gorp.Context, e **T36) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T36]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T36) (*T36, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T36]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T37 struct {
	Key  [16]byte
	Name string
	N    int64
	F37  int32
}

func (t T37) GorpKey() [16]byte { return t.Key }

func (t T37) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T37) DecodeOrc(r *orc.Reader) error {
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

func Use37(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T37]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T37]{
			gorp.NewSortedIndex[[16]byte, *T37, string]("name", func(e **T37) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T37{&T37{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T37
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T37](func(_ gorp.Context, e **T37) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T37]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T37) (*T37, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T37]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T38 struct {
	Key  [16]byte
	Name string
	N    int64
	F38  int32
}

func (t T38) GorpKey() [16]byte { return t.Key }

func (t T38) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T38) DecodeOrc(r *orc.Reader) error {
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

func Use38(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T38]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T38]{
			gorp.NewSortedIndex[[16]byte, *T38, string]("name", func(e **T38) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T38{&T38{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T38
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T38](func(_ gorp.Context, e **T38) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T38]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T38) (*T38, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T38]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}

type T39 struct {
	Key  [16]byte
	Name string
	N    int64
	F39  int32
}

func (t T39) GorpKey() [16]byte { return t.Key }

func (t T39) EncodeOrc(w *orc.Writer) error {
	w.Write(t.Key[:])
	w.String(t.Name)
	w.Int64(t.N)
	return nil
}

func (t *T39) DecodeOrc(r *orc.Reader) error {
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

func Use39(ctx context.Context, db *gorp.DB) error {
	t, err := gorp.OpenTable(ctx, gorp.TableConfig[[16]byte, *T39]{
		DB: db,
		Indexes: []gorp.Index[[16]byte, *T39]{
			gorp.NewSortedIndex[[16]byte, *T39, string]("name", func(e **T39) string { return (*e).Name }),
		},
	})
	if err != nil {
		return err
	}
	es := []*T39{&T39{Name: "a"}}
	if err := t.NewCreate().Entries(&es).Exec(ctx, db); err != nil {
		return err
	}
	var r []*T39
	if err := t.NewRetrieve().Where(gorp.Match[[16]byte, *T39](func(_ gorp.Context, e **T39) (bool, error) { return (*e).N > 0, nil })).Entries(&r).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewUpdate().Where(gorp.MatchKeys[[16]byte, *T39]([16]byte{})).ChangeErr(func(_ gorp.Context, e *T39) (*T39, error) { return e, nil }).Exec(ctx, db); err != nil {
		return err
	}
	if err := t.NewDelete().Where(gorp.MatchKeys[[16]byte, *T39]([16]byte{})).Exec(ctx, db); err != nil {
		return err
	}
	return t.Close()
}
// 1860724250
// 2291316649
// 688913759
