// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// This package only supports little-endian architectures. The unsafe byte-level
// operations assume little-endian memory layout.
//go:build 386 || amd64 || arm || arm64 || loong64 || mips64le || mipsle || ppc64le || riscv64 || wasm

// Package unsafe reinterprets slices, maps, and values of one type as another type
// without a copy.
package unsafe

import (
	"fmt"
	"unsafe"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/types"
)

// ReinterpretSlice re-interprets a slice of one type as a slice of another type that
// has the same size. A and B must have the same size (i.e. float32 -> uint32,
// int64 -> uint64). Panics if sizes don't match.
func ReinterpretSlice[A, B types.Sized](in []A) []B {
	var a A
	var b B
	if unsafe.Sizeof(a) != unsafe.Sizeof(b) {
		panic(fmt.Sprintf(
			"unsafe.ReinterpretSlice: mismatched sizes %d (%s) and %d (%s)",
			unsafe.Sizeof(a),
			types.Name[A](),
			unsafe.Sizeof(b),
			types.Name[B](),
		))
	}
	if len(in) == 0 {
		return nil
	}
	return unsafe.Slice((*B)(unsafe.Pointer(&in[0])), len(in))
}

// CastSlice reinterprets a slice of one type as a slice of another type with different
// element sizes. The output slice length is calculated based on the byte sizes of the
// types: len(output) = len(input) * sizeof(A) / sizeof(B). This is useful for
// reinterpreting data between types of different densities (e.g., []float64 to
// []uint8).
//
// The total byte count must divide evenly by the target type size.
func CastSlice[A, B types.Sized](in []A) []B {
	if len(in) == 0 {
		return nil
	}
	var (
		a     A
		b     B
		sizeA = unsafe.Sizeof(a)
		sizeB = unsafe.Sizeof(b)
	)
	totalBytes := uintptr(len(in)) * sizeA
	if totalBytes%sizeB != 0 {
		panic(fmt.Sprintf(
			"unsafe.CastSlice: incompatible element size %v (%s) with total byte length %v and element with size %v (%s)",
			sizeA,
			types.Name[A](),
			totalBytes,
			sizeB,
			types.Name[B](),
		))
	}
	newLen := int(totalBytes / sizeB)
	ptr := unsafe.Pointer(&in[0])
	// An aligned slice casts in place, with no copy.
	if uintptr(ptr)%unsafe.Alignof(b) == 0 {
		return unsafe.Slice((*B)(ptr), newLen)
	}
	out := make([]B, newLen)
	srcBytes := unsafe.Slice((*byte)(ptr), totalBytes)
	dstBytes := unsafe.Slice((*byte)(unsafe.Pointer(&out[0])), totalBytes)
	copy(dstBytes, srcBytes)
	return out
}

// CastBytes reinterprets a byte slice as a single value of type T. Returns an error if
// the byte slice is shorter than sizeof(T).
func CastBytes[T types.Sized](bytes []byte) (T, error) {
	var t T
	if uintptr(len(bytes)) < unsafe.Sizeof(t) {
		return t, errors.Newf(
			"unsafe.CastBytes: byte slice too short (%d bytes) for %s (%d bytes)",
			len(bytes),
			types.Name[T](),
			unsafe.Sizeof(t),
		)
	}
	return *(*T)(unsafe.Pointer(&bytes[0])), nil
}
