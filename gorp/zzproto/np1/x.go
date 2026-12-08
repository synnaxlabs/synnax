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
// 2867525497
// 157031826
// 2906622294
