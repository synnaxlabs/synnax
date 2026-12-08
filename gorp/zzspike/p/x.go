package p

import (
	"uuid"

	"github.com/synnaxlabs/gorp"
)

type T0 struct {
	Key uuid.UUID
	Name string
	F0 int8
}

func (t T0) GorpKey() uuid.UUID { return t.Key }

type T1 struct {
	Key uuid.UUID
	Name string
	F1 int16
}

func (t T1) GorpKey() uuid.UUID { return t.Key }

type T2 struct {
	Key uuid.UUID
	Name string
	F2 int64
}

func (t T2) GorpKey() uuid.UUID { return t.Key }

type T3 struct {
	Key uuid.UUID
	Name string
	F3 int32
}

func (t T3) GorpKey() uuid.UUID { return t.Key }

type T4 struct {
	Key uuid.UUID
	Name string
	F4 int8
}

func (t T4) GorpKey() uuid.UUID { return t.Key }

type T5 struct {
	Key uuid.UUID
	Name string
	F5 int16
}

func (t T5) GorpKey() uuid.UUID { return t.Key }

type T6 struct {
	Key uuid.UUID
	Name string
	F6 int64
}

func (t T6) GorpKey() uuid.UUID { return t.Key }

type T7 struct {
	Key uuid.UUID
	Name string
	F7 int32
}

func (t T7) GorpKey() uuid.UUID { return t.Key }

type T8 struct {
	Key uuid.UUID
	Name string
	F8 int8
}

func (t T8) GorpKey() uuid.UUID { return t.Key }

type T9 struct {
	Key uuid.UUID
	Name string
	F9 int16
}

func (t T9) GorpKey() uuid.UUID { return t.Key }

type T10 struct {
	Key uuid.UUID
	Name string
	F10 int64
}

func (t T10) GorpKey() uuid.UUID { return t.Key }

type T11 struct {
	Key uuid.UUID
	Name string
	F11 int32
}

func (t T11) GorpKey() uuid.UUID { return t.Key }

type T12 struct {
	Key uuid.UUID
	Name string
	F12 int8
}

func (t T12) GorpKey() uuid.UUID { return t.Key }

type T13 struct {
	Key uuid.UUID
	Name string
	F13 int16
}

func (t T13) GorpKey() uuid.UUID { return t.Key }

type T14 struct {
	Key uuid.UUID
	Name string
	F14 int64
}

func (t T14) GorpKey() uuid.UUID { return t.Key }

type T15 struct {
	Key uuid.UUID
	Name string
	F15 int32
}

func (t T15) GorpKey() uuid.UUID { return t.Key }

type T16 struct {
	Key uuid.UUID
	Name string
	F16 int8
}

func (t T16) GorpKey() uuid.UUID { return t.Key }

type T17 struct {
	Key uuid.UUID
	Name string
	F17 int16
}

func (t T17) GorpKey() uuid.UUID { return t.Key }

type T18 struct {
	Key uuid.UUID
	Name string
	F18 int64
}

func (t T18) GorpKey() uuid.UUID { return t.Key }

type T19 struct {
	Key uuid.UUID
	Name string
	F19 int32
}

func (t T19) GorpKey() uuid.UUID { return t.Key }

type T20 struct {
	Key uuid.UUID
	Name string
	F20 int8
}

func (t T20) GorpKey() uuid.UUID { return t.Key }

type T21 struct {
	Key uuid.UUID
	Name string
	F21 int16
}

func (t T21) GorpKey() uuid.UUID { return t.Key }

type T22 struct {
	Key uuid.UUID
	Name string
	F22 int64
}

func (t T22) GorpKey() uuid.UUID { return t.Key }

type T23 struct {
	Key uuid.UUID
	Name string
	F23 int32
}

func (t T23) GorpKey() uuid.UUID { return t.Key }

type T24 struct {
	Key uuid.UUID
	Name string
	F24 int8
}

func (t T24) GorpKey() uuid.UUID { return t.Key }

type T25 struct {
	Key uuid.UUID
	Name string
	F25 int16
}

func (t T25) GorpKey() uuid.UUID { return t.Key }

type T26 struct {
	Key uuid.UUID
	Name string
	F26 int64
}

func (t T26) GorpKey() uuid.UUID { return t.Key }

type T27 struct {
	Key uuid.UUID
	Name string
	F27 int32
}

func (t T27) GorpKey() uuid.UUID { return t.Key }

type T28 struct {
	Key uuid.UUID
	Name string
	F28 int8
}

func (t T28) GorpKey() uuid.UUID { return t.Key }

type T29 struct {
	Key uuid.UUID
	Name string
	F29 int16
}

func (t T29) GorpKey() uuid.UUID { return t.Key }

type T30 struct {
	Key uuid.UUID
	Name string
	F30 int64
}

func (t T30) GorpKey() uuid.UUID { return t.Key }

type T31 struct {
	Key uuid.UUID
	Name string
	F31 int32
}

func (t T31) GorpKey() uuid.UUID { return t.Key }

type T32 struct {
	Key uuid.UUID
	Name string
	F32 int8
}

func (t T32) GorpKey() uuid.UUID { return t.Key }

type T33 struct {
	Key uuid.UUID
	Name string
	F33 int16
}

func (t T33) GorpKey() uuid.UUID { return t.Key }

type T34 struct {
	Key uuid.UUID
	Name string
	F34 int64
}

func (t T34) GorpKey() uuid.UUID { return t.Key }

type T35 struct {
	Key uuid.UUID
	Name string
	F35 int32
}

func (t T35) GorpKey() uuid.UUID { return t.Key }

type T36 struct {
	Key uuid.UUID
	Name string
	F36 int8
}

func (t T36) GorpKey() uuid.UUID { return t.Key }

type T37 struct {
	Key uuid.UUID
	Name string
	F37 int16
}

func (t T37) GorpKey() uuid.UUID { return t.Key }

type T38 struct {
	Key uuid.UUID
	Name string
	F38 int64
}

func (t T38) GorpKey() uuid.UUID { return t.Key }

type T39 struct {
	Key uuid.UUID
	Name string
	F39 int32
}

func (t T39) GorpKey() uuid.UUID { return t.Key }

var All = []any{
	(*gorp.Table[uuid.UUID, *T0])(nil),
	(*gorp.Table[uuid.UUID, *T1])(nil),
	(*gorp.Table[uuid.UUID, *T2])(nil),
	(*gorp.Table[uuid.UUID, *T3])(nil),
	(*gorp.Table[uuid.UUID, *T4])(nil),
	(*gorp.Table[uuid.UUID, *T5])(nil),
	(*gorp.Table[uuid.UUID, *T6])(nil),
	(*gorp.Table[uuid.UUID, *T7])(nil),
	(*gorp.Table[uuid.UUID, *T8])(nil),
	(*gorp.Table[uuid.UUID, *T9])(nil),
	(*gorp.Table[uuid.UUID, *T10])(nil),
	(*gorp.Table[uuid.UUID, *T11])(nil),
	(*gorp.Table[uuid.UUID, *T12])(nil),
	(*gorp.Table[uuid.UUID, *T13])(nil),
	(*gorp.Table[uuid.UUID, *T14])(nil),
	(*gorp.Table[uuid.UUID, *T15])(nil),
	(*gorp.Table[uuid.UUID, *T16])(nil),
	(*gorp.Table[uuid.UUID, *T17])(nil),
	(*gorp.Table[uuid.UUID, *T18])(nil),
	(*gorp.Table[uuid.UUID, *T19])(nil),
	(*gorp.Table[uuid.UUID, *T20])(nil),
	(*gorp.Table[uuid.UUID, *T21])(nil),
	(*gorp.Table[uuid.UUID, *T22])(nil),
	(*gorp.Table[uuid.UUID, *T23])(nil),
	(*gorp.Table[uuid.UUID, *T24])(nil),
	(*gorp.Table[uuid.UUID, *T25])(nil),
	(*gorp.Table[uuid.UUID, *T26])(nil),
	(*gorp.Table[uuid.UUID, *T27])(nil),
	(*gorp.Table[uuid.UUID, *T28])(nil),
	(*gorp.Table[uuid.UUID, *T29])(nil),
	(*gorp.Table[uuid.UUID, *T30])(nil),
	(*gorp.Table[uuid.UUID, *T31])(nil),
	(*gorp.Table[uuid.UUID, *T32])(nil),
	(*gorp.Table[uuid.UUID, *T33])(nil),
	(*gorp.Table[uuid.UUID, *T34])(nil),
	(*gorp.Table[uuid.UUID, *T35])(nil),
	(*gorp.Table[uuid.UUID, *T36])(nil),
	(*gorp.Table[uuid.UUID, *T37])(nil),
	(*gorp.Table[uuid.UUID, *T38])(nil),
	(*gorp.Table[uuid.UUID, *T39])(nil),
}
// x
