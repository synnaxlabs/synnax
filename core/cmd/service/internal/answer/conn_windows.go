// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package answer

import (
	"io"
	"os"
	"regexp"
	"time"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sys/windows"
)

const pipePrefix = `\\.\pipe\synnax-core-`

var pipeID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Conn is the pipe of the program that asked for a command. That program cannot act as
// the user of this process.
type Conn struct {
	path string
	// pipe is nil until the first use.
	pipe *os.File
}

// Open returns the pipe with the given ID, which the program that started this process
// made. The ID is 32 lowercase hexadecimal digits, so it cannot name another file.
// Windows does not use the standard input of the command. The caller must call Answer.
func Open(id string, _ io.Reader) (*Conn, error) {
	if !pipeID.MatchString(id) {
		return nil, errors.Mark(
			errors.New("the ID of a pipe is 32 lowercase hexadecimal digits"),
			validate.ErrValidation,
		)
	}
	return &Conn{path: pipePrefix + id}, nil
}

// open opens the pipe for access. The pipe of a program that sends nothing cannot open
// for a read.
func (c *Conn) open(access uint32) error {
	if c.pipe != nil {
		return nil
	}
	path, err := windows.UTF16PtrFromString(c.path)
	if err != nil {
		return err
	}
	const flags = windows.SECURITY_SQOS_PRESENT | windows.SECURITY_ANONYMOUS |
		// Go can stop only a read or a write of such a handle.
		windows.FILE_FLAG_OVERLAPPED
	handle, err := windows.CreateFile(
		path,
		access,
		0,
		nil,
		windows.OPEN_EXISTING,
		flags,
		0,
	)
	if err != nil {
		return errors.Wrap(err, "failed to open the pipe of the management tool")
	}
	c.pipe = os.NewFile(uintptr(handle), c.path)
	return nil
}

// SetReadDeadline sets when each later Read fails.
func (c *Conn) SetReadDeadline(t time.Time) error {
	if err := c.open(windows.GENERIC_READ | windows.GENERIC_WRITE); err != nil {
		return err
	}
	return c.pipe.SetReadDeadline(t)
}

// Read implements io.Reader.
func (c *Conn) Read(p []byte) (int, error) {
	if err := c.open(windows.GENERIC_READ | windows.GENERIC_WRITE); err != nil {
		return 0, err
	}
	return c.pipe.Read(p)
}

// Answer writes the answer for result, the error of the command, and closes the pipe.
// After a success, the answer holds data, which is empty for a command that returns
// none.
func (c *Conn) Answer(data []byte, result error) error {
	if err := c.open(windows.GENERIC_WRITE); err != nil {
		return err
	}
	err := c.pipe.SetWriteDeadline(time.Now().Add(writeTimeout))
	return errors.Combine(
		errors.Combine(err, Write(c.pipe, data, result)),
		c.pipe.Close(),
	)
}
