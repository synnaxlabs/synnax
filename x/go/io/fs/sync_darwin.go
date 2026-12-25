// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs

import (
	"os"

	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/unix"
)

// syncFile makes the writes to f durable, as os.File.Sync does. On macOS, that method
// does not tell the Go scheduler that it waits, so each sync holds a processor until
// the disk is done. With as many syncs as processors, no other goroutine runs.
func syncFile(f *os.File) error {
	conn, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var syncErr error
	if err := conn.Control(func(fd uintptr) { syncErr = fullSync(fd) }); err != nil {
		// Control fails only when f is closed, and only Sync reports that as
		// os.ErrClosed.
		return f.Sync()
	}
	if syncErr != nil {
		return &os.PathError{Op: "sync", Path: f.Name(), Err: syncErr}
	}
	return nil
}

func fullSync(fd uintptr) error {
	for {
		_, err := unix.FcntlInt(fd, unix.F_FULLFSYNC, 0)
		// Some file systems, such as SMB, have no full sync.
		if errors.Is(err, unix.ENOTSUP) {
			err = unix.Fsync(int(fd))
		}
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
