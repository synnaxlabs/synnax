// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build darwin

package answer

import (
	"io"
	"net"
	"os"
	"time"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// StdinID is the ID of the connection that the control job gives a command as its
// standard input.
const StdinID = "-"

// Conn is the connection to the program that asked for a command.
type Conn struct{ net.Conn }

// Open returns the connection with the given ID, which must be StdinID. in is the
// standard input of the command. The caller must call Answer.
func Open(id string, in io.Reader) (*Conn, error) {
	if id != StdinID {
		return nil, errors.Mark(
			errors.Newf("the ID of the connection is %s", StdinID),
			validate.ErrValidation,
		)
	}
	f, ok := in.(*os.File)
	if !ok {
		return nil, errors.Newf("the standard input is a %T, and no connection", in)
	}
	conn, err := net.FileConn(f)
	if err != nil {
		return nil, errors.Wrap(err, "the standard input is no connection")
	}
	return &Conn{Conn: conn}, nil
}

// Answer writes the answer for result, the error of the command, and closes the
// connection. After a success, the answer holds data, which is empty for a command that
// returns none.
func (c *Conn) Answer(data []byte, result error) error {
	err := c.SetWriteDeadline(time.Now().Add(writeTimeout))
	return errors.Combine(errors.Combine(err, Write(c, data, result)), c.Close())
}
