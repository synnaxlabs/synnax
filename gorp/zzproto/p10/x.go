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
	F0 int32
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
	F1 int32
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
	F2 int32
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
	F3 int32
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
	F4 int32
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
	F5 int32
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
	F6 int32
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
	F7 int32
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
	F8 int32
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
	F9 int32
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
// 285383034
// 216709073
// 15562712
