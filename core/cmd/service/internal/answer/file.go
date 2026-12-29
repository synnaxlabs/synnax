// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package answer

import (
	"encoding/binary"
	"io"
	"time"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

const (
	// maxFileSize is far over the size of a Core, and keeps a program from filling the
	// disk.
	maxFileSize = 1 << 30
	readTimeout = 30 * time.Second
	sizeLength  = 8
)

// source is a connection that can stop a read that takes too long.
type source interface {
	io.Reader
	SetReadDeadline(t time.Time) error
}

// file reads the content of one file from src: its size as 8 bytes, big-endian, and
// then its bytes.
type file struct {
	src source
	// left is how many bytes are left, once sized is true.
	left  uint64
	sized bool
}

// NewFile returns the content of the one file that the program at the other end of src
// sends. A read returns io.ErrUnexpectedEOF when the program stops before the end of
// the file, and a validation error for a file over 1 GiB.
func NewFile(src source) io.Reader { return &file{src: src} }

// Read implements io.Reader.
func (f *file) Read(p []byte) (int, error) {
	if !f.sized {
		if err := f.readSize(); err != nil {
			return 0, err
		}
	}
	if f.left == 0 {
		return 0, io.EOF
	}
	if uint64(len(p)) > f.left {
		p = p[:f.left]
	}
	n, err := f.read(p)
	f.left -= uint64(n)
	return n, err
}

func (f *file) readSize() error {
	size := make([]byte, sizeLength)
	for read := 0; read < sizeLength; {
		n, err := f.read(size[read:])
		if err != nil {
			return err
		}
		read += n
	}
	f.left, f.sized = binary.BigEndian.Uint64(size), true
	if f.left > maxFileSize {
		f.left = 0
		return errors.Mark(
			errors.New("the file is larger than 1 GiB, so it is not a Core"),
			validate.ErrValidation,
		)
	}
	return nil
}

// read reads some of the bytes that must still come.
func (f *file) read(p []byte) (int, error) {
	if err := f.src.SetReadDeadline(time.Now().Add(readTimeout)); err != nil {
		return 0, err
	}
	n, err := f.src.Read(p)
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return n, errors.Wrap(err, "the management tool did not send the whole file")
}
