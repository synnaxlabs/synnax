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
	"context"
	"encoding/binary"
	"io"
	"os"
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
		return validate.Errorf("the file is larger than 1 GiB, so it is not a Core")
	}
	return nil
}

// read reads some of the bytes that must still come.
func (f *file) read(p []byte) (int, error) {
	if err := f.src.SetReadDeadline(time.Now().Add(readTimeout)); err != nil {
		return 0, err
	}
	n, err := f.src.Read(p)
	return n, sendError(err)
}

// stream reads bytes that come over hours from src.
type stream struct {
	ctx context.Context
	src source
	// limit is how long the next read can take.
	limit time.Duration
}

// NewStream returns the bytes that the program at the other end of src sends, without a
// size before them. The first ones can take as long as first, and each later read has
// 30 seconds. A read returns the error of ctx at most a second after ctx ends. It
// returns io.ErrUnexpectedEOF at the end of src, so the content must tell its own end.
func NewStream(ctx context.Context, src source, first time.Duration) io.Reader {
	return &stream{ctx: ctx, src: src, limit: first}
}

// Read implements io.Reader.
func (s *stream) Read(p []byte) (int, error) {
	for end := time.Now().Add(s.limit); ; {
		if err := s.ctx.Err(); err != nil {
			return 0, err
		}
		// A step that is over also ends a read that the context must stop.
		step := time.Now().Add(time.Second)
		if end.Before(step) {
			step = end
		}
		if err := s.src.SetReadDeadline(step); err != nil {
			return 0, err
		}
		n, err := s.src.Read(p)
		if n > 0 {
			s.limit = readTimeout
			return n, nil
		}
		if errors.Is(err, os.ErrDeadlineExceeded) && time.Now().Before(end) {
			continue
		}
		return 0, sendError(err)
	}
}

// sendError returns the error of a program that sends less than it must.
func sendError(err error) error {
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return errors.Wrap(err, "the management tool did not send all of it")
}
