// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem

import "github.com/synnaxlabs/x/errors"

// numberKind is the kind and byte size of a number type.
type numberKind struct {
	kind byte
	size int
}

var numberKinds = map[DataType]numberKind{
	Uint8T:   {'u', 1},
	Uint16T:  {'u', 2},
	Uint32T:  {'u', 4},
	Uint64T:  {'u', 8},
	Int8T:    {'i', 1},
	Int16T:   {'i', 2},
	Int32T:   {'i', 4},
	Int64T:   {'i', 8},
	Float32T: {'f', 4},
	Float64T: {'f', 8},
}

// Widen returns the one data type that holds samples of both a and b, by the NumPy rule
// for numbers: int64 with float64 gives float64, which loses integers above 2^53. A
// boolean widens to any number type, and int64 with timestamp gives int64. It returns
// an error when no type holds both, such as text against numbers.
func Widen(a, b DataType) (DataType, error) {
	if a == b {
		return a, nil
	}
	if int64Like(a) && int64Like(b) {
		return Int64T, nil
	}
	ka, aNumber := numberKinds[a]
	kb, bNumber := numberKinds[b]
	switch {
	case a == BooleanT && bNumber:
		return b, nil
	case b == BooleanT && aNumber:
		return a, nil
	case !aNumber || !bNumber:
		return "", errors.Newf("cannot widen %s and %s into one data type", a, b)
	}
	if ka.kind == kb.kind {
		if ka.size >= kb.size {
			return a, nil
		}
		return b, nil
	}
	if ka.kind == 'f' || kb.kind == 'f' {
		f, i := ka, kb
		if kb.kind == 'f' {
			f, i = kb, ka
		}
		if f.size == 8 || i.size > 2 {
			return Float64T, nil
		}
		return Float32T, nil
	}
	s, u, signed := ka, kb, a
	if kb.kind == 'i' {
		s, u, signed = kb, ka, b
	}
	switch {
	case u.size < s.size:
		return signed, nil
	case u.size == 1:
		return Int16T, nil
	case u.size == 2:
		return Int32T, nil
	case u.size == 4:
		return Int64T, nil
	default:
		return Float64T, nil
	}
}

func int64Like(dt DataType) bool { return dt == Int64T || dt == TimestampT }
