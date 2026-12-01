// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kv

import "bytes"

type IteratorOptions struct {
	LowerBound []byte
	UpperBound []byte
}

// Iterator iterates over key-value pairs in order. It is not necessary to exhaust the
// Iterator, but it is necessary to close it after use.
type Iterator interface {
	// First moves the iterator to the first key-value pair. Returns true if the
	// Iterator contains at least one key-value pair.
	First() bool
	// Last moves the iterator to the last key-value pair. Returns true if the Iterator
	// contains at least one key-value pair.
	Last() bool
	// Next advances to the next key-value pair. Returns true if the Iterator is
	// pointing to a valid key-value pair (i.e. an exhausted Iterator will return
	// false).
	Next() bool
	// Prev returns the previous key-value pair. Returns true if the Iterator is
	// pointing to a valid key-value pair (i.e. a reverse-exhausted Iterator will return
	// false).
	Prev() bool
	// Valid returns true if the iterator is currently positioned at a valid
	// key-value pair.
	Valid() bool
	// Key returns the key of the current key-value pair. Returns true if the iterator
	// is currently positioned at a valid key-value pair.
	Key() []byte
	// Value returns the value of the current key-value pair, or nil if the Iterator
	// is not pointing at a valid key. The caller must not modify the contents of the
	// returned slice, as it may change on subsequent movements.
	Value() []byte
	// Error returns any accumulated error.
	Error() error
	// Close closes the Iterator and returns any accumulated error.
	Close() error
}

// IterPrefix returns IteratorOptions, that when passed to writer.NewStreamIterator,
// will return an Iterator that only iterates over keys with the given prefix.
func IterPrefix(prefix []byte) IteratorOptions {
	return IteratorOptions{LowerBound: prefix, UpperBound: prefixUpperBound(prefix)}
}

func prefixUpperBound(lower []byte) []byte {
	upper := bytes.Clone(lower)
	for i := len(upper) - 1; i >= 0; i-- {
		upper[i]++
		if upper[i] != 0 {
			return upper[:i+1]
		}
	}
	return nil
}
