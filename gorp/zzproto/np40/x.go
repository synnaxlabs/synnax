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

func Use0(ctx context.Context, db *gorp.DB) (*T0, error) {
	var r *T0
	err := gorp.NewRetrieve[[16]byte, *T0]().Where(gorp.MatchKeys[[16]byte, *T0]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use1(ctx context.Context, db *gorp.DB) (*T1, error) {
	var r *T1
	err := gorp.NewRetrieve[[16]byte, *T1]().Where(gorp.MatchKeys[[16]byte, *T1]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use2(ctx context.Context, db *gorp.DB) (*T2, error) {
	var r *T2
	err := gorp.NewRetrieve[[16]byte, *T2]().Where(gorp.MatchKeys[[16]byte, *T2]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use3(ctx context.Context, db *gorp.DB) (*T3, error) {
	var r *T3
	err := gorp.NewRetrieve[[16]byte, *T3]().Where(gorp.MatchKeys[[16]byte, *T3]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use4(ctx context.Context, db *gorp.DB) (*T4, error) {
	var r *T4
	err := gorp.NewRetrieve[[16]byte, *T4]().Where(gorp.MatchKeys[[16]byte, *T4]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use5(ctx context.Context, db *gorp.DB) (*T5, error) {
	var r *T5
	err := gorp.NewRetrieve[[16]byte, *T5]().Where(gorp.MatchKeys[[16]byte, *T5]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use6(ctx context.Context, db *gorp.DB) (*T6, error) {
	var r *T6
	err := gorp.NewRetrieve[[16]byte, *T6]().Where(gorp.MatchKeys[[16]byte, *T6]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use7(ctx context.Context, db *gorp.DB) (*T7, error) {
	var r *T7
	err := gorp.NewRetrieve[[16]byte, *T7]().Where(gorp.MatchKeys[[16]byte, *T7]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use8(ctx context.Context, db *gorp.DB) (*T8, error) {
	var r *T8
	err := gorp.NewRetrieve[[16]byte, *T8]().Where(gorp.MatchKeys[[16]byte, *T8]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use9(ctx context.Context, db *gorp.DB) (*T9, error) {
	var r *T9
	err := gorp.NewRetrieve[[16]byte, *T9]().Where(gorp.MatchKeys[[16]byte, *T9]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use10(ctx context.Context, db *gorp.DB) (*T10, error) {
	var r *T10
	err := gorp.NewRetrieve[[16]byte, *T10]().Where(gorp.MatchKeys[[16]byte, *T10]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use11(ctx context.Context, db *gorp.DB) (*T11, error) {
	var r *T11
	err := gorp.NewRetrieve[[16]byte, *T11]().Where(gorp.MatchKeys[[16]byte, *T11]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use12(ctx context.Context, db *gorp.DB) (*T12, error) {
	var r *T12
	err := gorp.NewRetrieve[[16]byte, *T12]().Where(gorp.MatchKeys[[16]byte, *T12]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use13(ctx context.Context, db *gorp.DB) (*T13, error) {
	var r *T13
	err := gorp.NewRetrieve[[16]byte, *T13]().Where(gorp.MatchKeys[[16]byte, *T13]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use14(ctx context.Context, db *gorp.DB) (*T14, error) {
	var r *T14
	err := gorp.NewRetrieve[[16]byte, *T14]().Where(gorp.MatchKeys[[16]byte, *T14]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use15(ctx context.Context, db *gorp.DB) (*T15, error) {
	var r *T15
	err := gorp.NewRetrieve[[16]byte, *T15]().Where(gorp.MatchKeys[[16]byte, *T15]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use16(ctx context.Context, db *gorp.DB) (*T16, error) {
	var r *T16
	err := gorp.NewRetrieve[[16]byte, *T16]().Where(gorp.MatchKeys[[16]byte, *T16]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use17(ctx context.Context, db *gorp.DB) (*T17, error) {
	var r *T17
	err := gorp.NewRetrieve[[16]byte, *T17]().Where(gorp.MatchKeys[[16]byte, *T17]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use18(ctx context.Context, db *gorp.DB) (*T18, error) {
	var r *T18
	err := gorp.NewRetrieve[[16]byte, *T18]().Where(gorp.MatchKeys[[16]byte, *T18]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use19(ctx context.Context, db *gorp.DB) (*T19, error) {
	var r *T19
	err := gorp.NewRetrieve[[16]byte, *T19]().Where(gorp.MatchKeys[[16]byte, *T19]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use20(ctx context.Context, db *gorp.DB) (*T20, error) {
	var r *T20
	err := gorp.NewRetrieve[[16]byte, *T20]().Where(gorp.MatchKeys[[16]byte, *T20]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use21(ctx context.Context, db *gorp.DB) (*T21, error) {
	var r *T21
	err := gorp.NewRetrieve[[16]byte, *T21]().Where(gorp.MatchKeys[[16]byte, *T21]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use22(ctx context.Context, db *gorp.DB) (*T22, error) {
	var r *T22
	err := gorp.NewRetrieve[[16]byte, *T22]().Where(gorp.MatchKeys[[16]byte, *T22]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use23(ctx context.Context, db *gorp.DB) (*T23, error) {
	var r *T23
	err := gorp.NewRetrieve[[16]byte, *T23]().Where(gorp.MatchKeys[[16]byte, *T23]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use24(ctx context.Context, db *gorp.DB) (*T24, error) {
	var r *T24
	err := gorp.NewRetrieve[[16]byte, *T24]().Where(gorp.MatchKeys[[16]byte, *T24]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use25(ctx context.Context, db *gorp.DB) (*T25, error) {
	var r *T25
	err := gorp.NewRetrieve[[16]byte, *T25]().Where(gorp.MatchKeys[[16]byte, *T25]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use26(ctx context.Context, db *gorp.DB) (*T26, error) {
	var r *T26
	err := gorp.NewRetrieve[[16]byte, *T26]().Where(gorp.MatchKeys[[16]byte, *T26]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use27(ctx context.Context, db *gorp.DB) (*T27, error) {
	var r *T27
	err := gorp.NewRetrieve[[16]byte, *T27]().Where(gorp.MatchKeys[[16]byte, *T27]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use28(ctx context.Context, db *gorp.DB) (*T28, error) {
	var r *T28
	err := gorp.NewRetrieve[[16]byte, *T28]().Where(gorp.MatchKeys[[16]byte, *T28]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use29(ctx context.Context, db *gorp.DB) (*T29, error) {
	var r *T29
	err := gorp.NewRetrieve[[16]byte, *T29]().Where(gorp.MatchKeys[[16]byte, *T29]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use30(ctx context.Context, db *gorp.DB) (*T30, error) {
	var r *T30
	err := gorp.NewRetrieve[[16]byte, *T30]().Where(gorp.MatchKeys[[16]byte, *T30]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use31(ctx context.Context, db *gorp.DB) (*T31, error) {
	var r *T31
	err := gorp.NewRetrieve[[16]byte, *T31]().Where(gorp.MatchKeys[[16]byte, *T31]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use32(ctx context.Context, db *gorp.DB) (*T32, error) {
	var r *T32
	err := gorp.NewRetrieve[[16]byte, *T32]().Where(gorp.MatchKeys[[16]byte, *T32]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use33(ctx context.Context, db *gorp.DB) (*T33, error) {
	var r *T33
	err := gorp.NewRetrieve[[16]byte, *T33]().Where(gorp.MatchKeys[[16]byte, *T33]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use34(ctx context.Context, db *gorp.DB) (*T34, error) {
	var r *T34
	err := gorp.NewRetrieve[[16]byte, *T34]().Where(gorp.MatchKeys[[16]byte, *T34]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use35(ctx context.Context, db *gorp.DB) (*T35, error) {
	var r *T35
	err := gorp.NewRetrieve[[16]byte, *T35]().Where(gorp.MatchKeys[[16]byte, *T35]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use36(ctx context.Context, db *gorp.DB) (*T36, error) {
	var r *T36
	err := gorp.NewRetrieve[[16]byte, *T36]().Where(gorp.MatchKeys[[16]byte, *T36]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use37(ctx context.Context, db *gorp.DB) (*T37, error) {
	var r *T37
	err := gorp.NewRetrieve[[16]byte, *T37]().Where(gorp.MatchKeys[[16]byte, *T37]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use38(ctx context.Context, db *gorp.DB) (*T38, error) {
	var r *T38
	err := gorp.NewRetrieve[[16]byte, *T38]().Where(gorp.MatchKeys[[16]byte, *T38]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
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

func Use39(ctx context.Context, db *gorp.DB) (*T39, error) {
	var r *T39
	err := gorp.NewRetrieve[[16]byte, *T39]().Where(gorp.MatchKeys[[16]byte, *T39]([16]byte{})).Entry(&r).Exec(ctx, db)
	return r, err
}
// 2314629811
// 151955305
// 1388120199
