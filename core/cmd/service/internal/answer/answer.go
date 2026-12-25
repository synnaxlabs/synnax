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
// administrator to the program that asked for it, and the content of a file the other
// way. An answer is one line of text: "ok", or why the command failed.
package answer

import (
	"bufio"
	"io"
	"strings"
	"time"

	"github.com/synnaxlabs/x/errors"
)

const (
	ok           = "ok"
	maxSize      = 4096
	writeTimeout = 30 * time.Second
)

// Write writes the answer for result, the error of the command, to w.
func Write(w io.Writer, result error) error {
	line := ok
	if result != nil {
		line = strings.ReplaceAll(result.Error(), "\n", " ")
	}
	if len(line) >= maxSize {
		line = strings.ToValidUTF8(line[:maxSize-1], "")
	}
	_, err := io.WriteString(w, line+"\n")
	return err
}

// Read reads an answer from r. It returns nil when the command succeeded, and why the
// command failed otherwise.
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
