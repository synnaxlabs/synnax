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
	"github.com/synnaxlabs/x/io/fs/internal/flush"
	"golang.org/x/sys/unix"
)

type syncer struct{ flushes flush.Group }

// syncFile makes the writes to f durable, as os.File.Sync does. On macOS, that method
// does not tell the Go scheduler that it waits, so each sync holds a processor until
// the disk is done. With as many syncs as processors, no other goroutine runs.
//
// F_FULLFSYNC flushes the whole cache of the drive, so syncs that wait at the same time
// share one. fcntl(2): "data that had been fsync'd on the same device before is
// guaranteed to be persisted when this call returns".
func (s *syncer) syncFile(f *os.File) error {
	conn, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var syncErr error
	// Control keeps fd open until it returns, so a Close during the wait cannot fail a
	// flush that other files share.
	if err := conn.Control(func(fd uintptr) { syncErr = s.syncFD(fd) }); err != nil {
		// Control fails only when f is closed, and only Sync reports that as
		// os.ErrClosed.
		return f.Sync()
	}
	if syncErr != nil {
		return &os.PathError{Op: "sync", Path: f.Name(), Err: syncErr}
	}
	return nil
}

func (s *syncer) syncFD(fd uintptr) error {
	var stat unix.Stat_t
	if err := retry(func() error { return unix.Fstat(int(fd), &stat) }); err != nil {
		return err
	}
	return s.flushes.Sync(
		uint64(stat.Dev),
		func() error { return plainSync(fd) },
		func() error { return fullSync(fd) },
	)
}

func plainSync(fd uintptr) error {
	return retry(func() error { return unix.Fsync(int(fd)) })
}

func fullSync(fd uintptr) error {
	err := retry(func() error {
		_, err := unix.FcntlInt(fd, unix.F_FULLFSYNC, 0)
		return err
	})
	// Some file systems, such as SMB, have no full sync.
	if errors.Is(err, unix.ENOTSUP) {
		return plainSync(fd)
	}
	return err
}

// retry calls f until a signal does not interrupt it.
func retry(f func() error) error {
	for {
		if err := f(); !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
