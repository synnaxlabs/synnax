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
	r.nilEntries = false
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
	r.entries.bindValues(valuePointer[T, E]{value: value})
	r.nilEntries = false
	return r
}

// valueBind is the values that a pointer entry E points to and that a read binds: a
// slice of them, or one value.
type valueBind[E any] interface {
	// multiple is true for a slice, and false for one value.
	multiple() bool
	// next zeroes the element past the end of a slice, growing the slice when it is
	// full, and returns a pointer to that element. For one value it zeroes the value
	// and returns a pointer to it.
	next() E
	// keep extends a slice over the element that next returned. It does nothing for
	// one value.
	keep()
	// put keeps a copy of the value that e points to: it appends the copy to a slice,
	// or sets one value to it.
	put(e E)
	// reset empties a slice and makes room for n elements. It does nothing for one
	// value.
	reset(n int)
	// replace sets a slice to a new slice of the values that entries point to, so
	// entries may point into the old slice, or sets one value to the first of them. It
	// returns the number of values set.
	replace(entries []E) int
	// all returns a pointer to each bound value.
	all() []E
	// mapInPlace replaces each bound value with the result of f, removes it from a
	// slice when f returns false, and returns the number of values kept.
	mapInPlace(f func(E) (E, bool, error)) (int, error)
	// slot returns a pointer to a pointer to a new zero value outside the binding, made
	// in one allocation.
	slot() *E
	// clear zeroes the value that e points to.
	clear(e E)
}

// newSlot returns a pointer to a pointer to a new zero T, made in one allocation.
func newSlot[T any, E interface{ *T }]() *E {
	s := new(struct {
		pointer E
		value   T
	})
	s.pointer = &s.value
	return &s.pointer
}

// clearIn zeroes the value that e points to.
func clearIn[T any, E interface{ *T }](e E) {
	var zero T
	*e = zero
}

// valueSlice is the valueBind of a slice of T.
type valueSlice[T any, E interface{ *T }] struct{ values *[]T }

func (v valueSlice[T, E]) multiple() bool { return true }

func (v valueSlice[T, E]) next() E { return E(nextIn(v.values)) }

func (v valueSlice[T, E]) keep() { keepIn(v.values) }

func (v valueSlice[T, E]) put(e E) { *v.values = append(*v.values, *e) }

func (v valueSlice[T, E]) reset(n int) { resetIn(v.values, n) }

func (v valueSlice[T, E]) replace(entries []E) int {
	values := make([]T, len(entries))
	for i, e := range entries {
		values[i] = *e
	}
	*v.values = values
	return len(entries)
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

func (v valueSlice[T, E]) slot() *E { return newSlot[T, E]() }

func (v valueSlice[T, E]) clear(e E) { clearIn[T](e) }

// valuePointer is the valueBind of one T.
type valuePointer[T any, E interface{ *T }] struct{ value *T }

func (v valuePointer[T, E]) multiple() bool { return false }

func (v valuePointer[T, E]) next() E {
	var zero T
	*v.value = zero
	return E(v.value)
}

func (v valuePointer[T, E]) keep() {}

func (v valuePointer[T, E]) put(e E) { *v.value = *e }

func (v valuePointer[T, E]) reset(int) {}

func (v valuePointer[T, E]) replace(entries []E) int {
	if len(entries) == 0 {
		return 0
	}
	*v.value = *entries[0]
	return 1
}

func (v valuePointer[T, E]) all() []E { return []E{E(v.value)} }

func (v valuePointer[T, E]) mapInPlace(f func(E) (E, bool, error)) (int, error) {
	n, ok, err := f(E(v.value))
	if err != nil || !ok {
		return 0, err
	}
	*v.value = *n
	return 1, nil
}

func (v valuePointer[T, E]) slot() *E { return newSlot[T, E]() }

func (v valuePointer[T, E]) clear(e E) { clearIn[T](e) }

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

// resetIn empties s and makes room for n elements when n is over one.
func resetIn[T any](s *[]T, n int) {
	if cap(*s) < n {
		// The first append makes the room for one element, so a read of one key that
		// finds nothing allocates nothing.
		if n == 1 {
			n = 0
		}
		*s = make([]T, 0, n)
		return
	}
	*s = (*s)[:0]
}

// blockSize is the most pointer entries that a read allocates at once. A query that
// keeps no entry after it ends doubles each next block instead, since no kept entry
// holds a large block alive.
const blockSize = 32

// newBlock returns an addressable array of n values of typ. An array of at most
// blockSize values has no slice header, so it is one allocation, and its type stays in
// the cache of reflect. A larger block is a slice, so that its size adds no type.
func newBlock(typ reflect.Type, n int) reflect.Value {
	if n <= blockSize {
		return reflect.New(reflect.ArrayOf(n, typ)).Elem()
	}
	return reflect.MakeSlice(reflect.SliceOf(typ), n, n)
}

// sink decodes the candidates of one read into the values that the read returns, so
// that a kept candidate needs no copy and a rejected one reuses its value. It holds
// copies of the pointers of a binding, never a pointer to the binding, so the query
// that owns the binding stays off the heap.
type sink[K Key, E Entry[K]] struct {
	// reader is what a read by key gets its candidates from. A scan leaves it unset.
	reader Reader[K, E]
	// entry is the bound entry, or nil.
	entry *E
	// entries is the bound slice, or nil.
	entries *[]E
	// buf holds the bound slice during the read, and flush writes it back, so the
	// read does not write the slice header to the heap for each kept candidate.
	buf []E
	// values is the slice that BindValues bound or the value that BindValue bound, or
	// nil.
	values valueBind[E]
	// cur is the value that the last candidate decoded into, or nil.
	cur E
	// slot is the block element that cur points to, kept for the next candidate when
	// the read rejects this one. It is invalid when the next candidate needs another.
	slot reflect.Value
	// block is the array that candidates decode into.
	block reflect.Value
	// used is the number of elements of block in use.
	used int
	// left caps the number of candidates that the read can still keep, or 0 when the
	// read does not know it.
	left int
	kept int
	// owned is true when the query that owns the read keeps no entry after it ends, so
	// each block can be larger than the one before.
	owned bool
	// direct is true when the candidate decodes straight into the bound value.
	direct bool
	// one is true when values is one value.
	one bool
}

// bind sets an unbound sink to keep candidates in the binding of entries. A direct sink
// decodes a candidate into the value that BindValue bound, so its read must keep any
// candidate it decodes. The read adds kept to the changes of entries when it ends.
func (s *sink[K, E]) bind(entries *Entries[K, E], direct bool) {
	switch {
	case entries.values != nil:
		s.values = entries.values
		s.one = !s.values.multiple()
		s.direct = direct && s.one
	case entries.entries != nil:
		s.entries = entries.entries
		s.buf = *s.entries
	default:
		s.entry = entries.entry
	}
}

// decode decodes data into a zeroed value and returns it. The sink must not be direct:
// a direct read decodes into values.next instead.
func (s *sink[K, E]) decode(d encoding.Decoder, data []byte) (E, error) {
	switch {
	case s.slot.IsValid():
		s.slot.SetZero()
	case s.one && isNil(s.cur):
		s.cur = *s.values.slot()
	case s.one:
		s.values.clear(s.cur)
	case s.values != nil:
		s.cur = s.values.next()
	default:
		s.cur = s.pointee()
	}
	return s.cur, d.Decode(data, s.cur)
}

// pointee points slot at the next element of the block and returns a pointer to it.
func (s *sink[K, E]) pointee() E {
	s.slot = s.nextSlot()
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
		n := s.nextBlockLen()
		if n == 1 {
			return reflect.New(reflect.TypeFor[E]().Elem()).Elem()
		}
		s.block = newBlock(reflect.TypeFor[E]().Elem(), n)
		s.used = 0
	}
	s.used++
	return s.block.Index(s.used - 1)
}

// nextBlockLen returns the length of the next block. A length of 1 means a lone value
// instead of a block.
func (s *sink[K, E]) nextBlockLen() int {
	if s.entries == nil {
		return 1
	}
	n := blockSize
	if s.owned && s.block.IsValid() {
		n = max(n, 2*s.block.Len())
	}
	if s.left > 0 {
		n = min(n, s.left)
	}
	return n
}

// keep keeps the last candidate in the binding.
func (s *sink[K, E]) keep() {
	s.kept++
	if s.entries != nil {
		s.buf = append(s.buf, s.cur)
		s.slot = reflect.Value{}
		return
	}
	switch {
	case s.one:
		// The bound value holds a copy, so the next candidate can reuse the slot.
		if !s.direct {
			s.values.put(s.cur)
		}
		return
	case s.values != nil:
		s.values.keep()
	case s.entry != nil:
		*s.entry = s.cur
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

// detach returns the last candidate, which the read holds outside the binding. For a
// BindValues binding it returns a copy, since the next candidate decodes into the same
// element.
func (s *sink[K, E]) detach() E {
	s.slot = reflect.Value{}
	if s.values == nil {
		return s.cur
	}
	c := reflect.New(reflect.TypeFor[E]().Elem())
	c.Elem().Set(reflect.ValueOf(s.cur).Elem())
	e, ok := reflect.TypeAssert[E](c)
	if !ok {
		panic("gorp: a copy holds a value of a type that E does not point to")
	}
	return e
}
