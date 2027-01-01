// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package io extends the standard io package with closers.
package io

import (
	"io"
	"slices"

	"github.com/synnaxlabs/x/errors"
)

// errNilCloser is the panic of a Close on a nil closer. Close checks for nil itself,
// because on some Windows CPUs a recovered nil dereference corrupts the heap
// (golang/go#81238).
var errNilCloser = errors.New("io: Close called on a nil closer")

// CloserFunc allows a function to implement the io.Closer interface.
type CloserFunc func() error

var _ io.Closer = CloserFunc(nil)

// Close implements io.Closer. It panics when c is nil.
func (c CloserFunc) Close() error {
	if c == nil {
		panic(errNilCloser)
	}
	return c()
}

// NoFailCloserFunc is an io.Closer that executes a function and returns nil.
type NoFailCloserFunc func()

var _ io.Closer = NoFailCloserFunc(nil)

// Close implements io.Closer. It panics when c is nil.
func (c NoFailCloserFunc) Close() error {
	if c == nil {
		panic(errNilCloser)
	}
	c()
	return nil
}

// MultiCloser is a collection of io.Closer objects that can be closed together. The
// Close method will close each closer in the collection in the reverse order they were
// added.
type MultiCloser []io.Closer

var _ io.Closer = MultiCloser(nil)

// Close implements io.Closer. It panics when m holds a nil closer.
func (m MultiCloser) Close() error {
	var err error
	for _, v := range slices.Backward(m) {
		if v == nil {
			panic(errNilCloser)
		}
		err = errors.Join(err, v.Close())
	}
	return err
}
