// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp

import (
	"reflect"
	"slices"

	"github.com/synnaxlabs/x/encoding"
)

// BindValues binds values, a slice of the entries that E points to, as the results of
// r. Exec decodes each result straight into an element of values, so no result is
// copied, and fills values as Retrieve.Entries fills a slice. BindValues replaces any
// earlier call to Entries, Entry, or BindValues.
func BindValues[K Key, T any, E interface {
	*T
	Entry[K]
}](r Retrieve[K, E], values *[]T) Retrieve[K, E] {
	r.entries.bindValues(valueSlice[T, E]{values: values})
	return r
}

// BindValue binds value, the entry that E points to, as the result of r. Exec fills
// value as Retrieve.Entry fills its entry: a read of one key with no filter that tests
// the decoded entry decodes straight into value, and a read with no result leaves value
// as it was and returns query.ErrNotFound. BindValue replaces any earlier call to
// Entries, Entry, BindValues, or BindValue.
func BindValue[K Key, T any, E interface {
	*T
	Entry[K]
}](r Retrieve[K, E], value *T) Retrieve[K, E] {
	r.entries.bindValue(valuePointer[T, E]{value: value})
	return r
}

// valueRef is the value that the pointer entry E points to.
type valueRef[E any] interface {
	// get returns a pointer to the value.
	get() E
	// zero zeroes the value and returns a pointer to it.
	zero() E
	// set copies the value that e points to into the value.
	set(e E)
}

// valuePointer is the valueRef of a *T.
type valuePointer[T any, E interface{ *T }] struct{ value *T }

func (v valuePointer[T, E]) get() E { return E(v.value) }

func (v valuePointer[T, E]) zero() E {
	var zero T
	*v.value = zero
	return E(v.value)
}

func (v valuePointer[T, E]) set(e E) { *v.value = *e }

// valueBind is a slice of the values that the pointer entry E points to.
type valueBind[E any] interface {
	// next zeroes the element past the end of the slice, growing the slice when it is
	// full, and returns a pointer to that element.
	next() E
	// keep extends the slice over the element that next returned.
	keep()
	// reset empties the slice and makes room for n elements.
	reset(n int)
	// replace sets the slice to the values that entries point to.
	replace(entries []E)
	// all returns a pointer to each element of the slice.
	all() []E
	// mapInPlace replaces each element with the result of f, or removes it when f
	// returns false, and returns the number of elements kept.
	mapInPlace(f func(E) (E, bool, error)) (int, error)
}

// valueSlice is the valueBind of a slice of T.
type valueSlice[T any, E interface{ *T }] struct{ values *[]T }

func (v valueSlice[T, E]) next() E { return E(nextIn(v.values)) }

func (v valueSlice[T, E]) keep() { keepIn(v.values) }

func (v valueSlice[T, E]) reset(n int) { resetIn(v.values, n) }

func (v valueSlice[T, E]) replace(entries []E) {
	values := (*v.values)[:0]
	for _, e := range entries {
		values = append(values, *e)
	}
	*v.values = values
}

func (v valueSlice[T, E]) all() []E {
	entries := make([]E, len(*v.values))
	for i := range *v.values {
		entries[i] = &(*v.values)[i]
	}
	return entries
}

func (v valueSlice[T, E]) mapInPlace(f func(E) (E, bool, error)) (int, error) {
	kept := (*v.values)[:0]
	for i := range *v.values {
		n, ok, err := f(E(&(*v.values)[i]))
		if err != nil {
			return 0, err
		}
		if ok {
			kept = append(kept, *n)
		}
	}
	*v.values = kept
	return len(kept), nil
}

// nextIn zeroes the element of s past its length, growing s when it is full, and
// returns a pointer to that element.
func nextIn[T any](s *[]T) *T {
	values := *s
	if len(values) == cap(values) {
		values = slices.Grow(values, 1)
		*s = values
	}
	e := &values[:len(values)+1][len(values)]
	var zero T
	*e = zero
	return e
}

// keepIn extends s over the element that nextIn returned.
func keepIn[T any](s *[]T) { *s = (*s)[:len(*s)+1] }

// resetIn empties s and makes room for n elements.
func resetIn[T any](s *[]T, n int) {
	if cap(*s) < n {
		*s = make([]T, 0, n)
		return
	}
	*s = (*s)[:0]
}

// blockSize is the most pointer entries that a read allocates at once.
const blockSize = 32

// sink decodes the candidates of one read into the values that the read returns, so
// that a kept candidate needs no copy and a rejected one reuses its value. It holds
// copies of the pointers of a binding, never a pointer to the binding, so the query
// that owns the binding stays off the heap.
type sink[K Key, E Entry[K]] struct {
	// entry is the bound entry, or nil.
	entry *E
	// entries is the bound slice, or nil.
	entries *[]E
	// buf holds the bound slice during the read, and flush writes it back, so the
	// read does not write the slice header to the heap for each kept candidate.
	buf []E
	// values is the slice that BindValues bound, or nil.
	values valueBind[E]
	// value is the value that BindValue bound, or nil.
	value valueRef[E]
	// cur points to the last candidate.
	cur *E
	// scratch holds a candidate that the binding does not hold. For a pointer E it
	// holds the pointer to the candidate.
	scratch *E
	// slot is the value that a pointer candidate decodes into, kept for the next
	// candidate when the read rejects it.
	slot reflect.Value
	// block is the array that pointer candidates decode into.
	block reflect.Value
	// used is the number of elements of block in use.
	used int
	// left caps the number of candidates that the read can still keep, or 0 when the
	// read does not know it.
	left int
	// kept is the number of candidates kept.
	kept int
	// pointer is true when E is a pointer.
	pointer bool
	// direct is true when the candidate decodes straight into the bound entry.
	direct bool
}

// bind sets a zero sink to keep candidates in the binding of entries. A direct sink
// decodes a value candidate into the bound entry, so its read must keep any candidate
// it decodes. The read adds kept to the changes of entries when it ends.
func (s *sink[K, E]) bind(entries *Entries[K, E], direct bool) {
	s.pointer = isPointer[E]()
	switch {
	case entries.values != nil:
		s.values = entries.values
	case entries.isMultiple:
		s.entries = entries.entries
		if s.entries != nil {
			s.buf = *s.entries
		}
	case entries.value != nil:
		s.value = entries.value
		s.direct = direct
	default:
		s.entry = entries.entry
		s.direct = direct && !s.pointer && s.entry != nil
	}
}

// decode decodes data into a zeroed value and returns a pointer to it.
func (s *sink[K, E]) decode(d encoding.Decoder, data []byte) (*E, error) {
	if s.pointer {
		return s.decodePointer(d, data)
	}
	e := s.target()
	if err := d.Decode(data, e); err != nil {
		return nil, err
	}
	s.cur = e
	return e, nil
}

// target returns the zeroed value that a candidate of a value E decodes into. The
// caller sets cur to it after the decode.
func (s *sink[K, E]) target() *E {
	var e *E
	switch {
	case s.entries != nil:
		if len(s.buf) == cap(s.buf) {
			s.buf = slices.Grow(s.buf, 1)
		}
		e = &s.buf[:len(s.buf)+1][len(s.buf)]
	case s.direct:
		e = s.entry
	default:
		if s.scratch == nil {
			s.scratch = new(E)
		}
		e = s.scratch
	}
	var zero E
	*e = zero
	return e
}

// decodePointer is decode for a pointer E.
func (s *sink[K, E]) decodePointer(d encoding.Decoder, data []byte) (*E, error) {
	if s.scratch == nil {
		s.scratch = new(E)
	}
	switch {
	case s.values != nil:
		*s.scratch = s.values.next()
	case s.direct:
		*s.scratch = s.value.zero()
	default:
		*s.scratch = s.pointee()
	}
	if err := d.Decode(data, *s.scratch); err != nil {
		return nil, err
	}
	s.cur = s.scratch
	return s.scratch, nil
}

// pointee returns a zeroed value of the type that E points to. It returns the value of
// the last candidate when the read did not keep it, and else the next element of the
// block.
func (s *sink[K, E]) pointee() E {
	if s.slot.IsValid() {
		s.slot.SetZero()
	} else {
		s.slot = s.nextSlot()
	}
	e, ok := reflect.TypeAssert[E](s.slot.Addr())
	if !ok {
		panic("gorp: a block holds values of a type that E does not point to")
	}
	return e
}

// nextSlot returns the next element of the block, and makes a new block when the block
// is full.
func (s *sink[K, E]) nextSlot() reflect.Value {
	if !s.block.IsValid() || s.used == s.block.Len() {
		n := 1
		if s.entries != nil {
			n = blockSize
			if s.left > 0 {
				n = min(n, s.left)
			}
		}
		s.block = reflect.MakeSlice(reflect.SliceOf(reflect.TypeFor[E]().Elem()), n, n)
		s.used = 0
	}
	s.used++
	return s.block.Index(s.used - 1)
}

// keep keeps the last candidate in the binding.
func (s *sink[K, E]) keep() {
	s.kept++
	switch {
	case s.entries == nil:
	case s.pointer:
		s.buf = append(s.buf, *s.cur)
		s.slot = reflect.Value{}
		return
	default:
		s.buf = s.buf[:len(s.buf)+1]
		return
	}
	switch {
	case s.values != nil:
		s.values.keep()
	case s.value != nil:
		// The bound value holds a copy, so the next candidate can reuse the slot.
		if !s.direct {
			s.value.set(*s.cur)
		}
		return
	case s.entry != nil:
		if !s.direct {
			*s.entry = *s.cur
		}
	default:
		return
	}
	s.slot = reflect.Value{}
}

// flush writes the kept candidates back to the bound slice.
func (s *sink[K, E]) flush() {
	if s.entries != nil {
		*s.entries = s.buf
	}
}

// detach returns the last candidate, which the read holds outside the binding.
func (s *sink[K, E]) detach() E {
	s.slot = reflect.Value{}
	return *s.cur
}
