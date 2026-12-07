// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package io

import (
	"github.com/synnaxlabs/x/io/fs"
)

// TrackedWriteCloser appends to a file and tracks the number of bytes written and the
// offset at which the write started.
type TrackedWriteCloser struct {
	fs.File
	// offset stores the offset of the write cursor at the start of the write.
	offset int64
	// len stores the number of bytes written by the writer.
	len int64
}

// NewTrackedWriteCloser opens a new WriteCloser at the end of the file that tracks the
// number of bytes written to the file and the offset at which the write started.
func NewTrackedWriteCloser(f fs.File) (*TrackedWriteCloser, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return &TrackedWriteCloser{File: f, offset: info.Size()}, nil
}

// Reset resets the tracked writer to the end of the file, setting Len() to zero and
// offset to the current end of the file.
func (o *TrackedWriteCloser) Reset() {
	o.offset += o.len
	o.len = 0
}

// Len returns the number of bytes written by the writer since it was opened or Reset()
// was called.
func (o *TrackedWriteCloser) Len() int64 { return o.len }

// Offset returns the offset of the write cursor at the start of the current write i.e.
// when the writer was opened or Reset() was called.
func (o *TrackedWriteCloser) Offset() int64 { return o.offset }

// Write implements the io.Writer interface.
func (o *TrackedWriteCloser) Write(p []byte) (n int, err error) {
	n, err = o.File.Write(p)
	o.len += int64(n)
	return n, err
}
