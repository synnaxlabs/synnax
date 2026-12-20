// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// sysIovecs is the iovec list that preadv hands the kernel. A vecRead keeps it, so a
// preadv of many blocks allocates nothing once the list has grown.
type sysIovecs = []unix.Iovec

// preadv reads into v.iovs at file offset v.at. It returns true, so RawConn.Read never
// waits for the poller, which a regular file does not use.
func (v *vecRead) preadv(fd uintptr) bool {
	v.sys = v.sys[:0]
	for _, b := range v.iovs {
		iov := unix.Iovec{Base: unsafe.SliceData(b)}
		iov.SetLen(len(b))
		v.sys = append(v.sys, iov)
	}
	const longBits = unix.SizeofLong * 8
	n, _, errno := unix.Syscall6(
		unix.SYS_PREADV,
		fd,
		uintptr(unsafe.Pointer(unsafe.SliceData(v.sys))),
		uintptr(len(v.sys)),
		uintptr(v.at),
		uintptr(uint64(v.at)>>(longBits-1)>>1),
		0,
	)
	clear(v.sys)
	v.n, v.err = int(n), nil
	if errno != 0 {
		v.n, v.err = 0, errno
	}
	return true
}
