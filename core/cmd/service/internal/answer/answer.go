// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

// Package answer carries the result of a command from a process with the rights of an
// administrator to the program that asked for it, and the content of a file in both
// directions. An answer is one line of text: "ok", or why the command failed. The
// answer of a command that returns data is "ok", a space, and the number of bytes, and
// the data follows the line.
package answer

import (
	"bufio"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/synnaxlabs/x/errors"
)

const (
	ok           = "ok"
	maxSize      = 4096
	writeTimeout = 30 * time.Second
)

// Write writes the answer for result, the error of the command, to w. After a success,
// it also writes data, which is empty for a command that returns none.
func Write(w io.Writer, data []byte, result error) error {
	line := ok
	if result != nil {
		data = nil
		line = strings.ReplaceAll(result.Error(), "\n", " ")
	} else if len(data) > 0 {
		line += " " + strconv.Itoa(len(data))
	}
	if len(line) >= maxSize {
		line = strings.ToValidUTF8(line[:maxSize-1], "")
	}
	if _, err := io.WriteString(w, line+"\n"); err != nil || len(data) == 0 {
		return err
	}
	_, err := w.Write(data)
	return err
}

// Read reads the answer of a command that returns no data from r. It returns nil when
// the command succeeded, and why the command failed otherwise.
func Read(r io.Reader) error {
	line, err := bufio.NewReader(io.LimitReader(r, maxSize)).ReadString('\n')
	if err != nil {
		return errors.Wrap(err, "the Core service gave no answer")
	}
	if line = strings.TrimSuffix(line, "\n"); line != ok {
		return errors.New(line)
	}
	return nil
}
