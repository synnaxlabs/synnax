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
	"os"
	"regexp"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sys/windows"
)

const pipePrefix = `\\.\pipe\synnax-core-`

var pipeID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Send writes the answer for data and result, as Write does, to the pipe with the given
// ID, which the program that started this process made. The ID is 32 lowercase
// hexadecimal digits, so it cannot name another file. The program at the other end of
// the pipe cannot act as the user of this process.
func Send(id string, data []byte, result error) error {
	if !pipeID.MatchString(id) {
		return errors.Mark(
			errors.New("the ID of a pipe is 32 lowercase hexadecimal digits"),
			validate.ErrValidation,
		)
	}
	path, err := windows.UTF16PtrFromString(pipePrefix + id)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(
		path,
		windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.SECURITY_SQOS_PRESENT|windows.SECURITY_ANONYMOUS,
		0,
	)
	if err != nil {
		return errors.Wrap(err, "failed to open the pipe for the result")
	}
	pipe := os.NewFile(uintptr(handle), pipePrefix+id)
	return errors.Combine(Write(pipe, data, result), pipe.Close())
}
