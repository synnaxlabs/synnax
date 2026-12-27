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

// sysPreadv keeps the iovec list that preadv hands the kernel, so a preadv of many
// blocks allocates nothing once the list has grown. The list is cleared after each
// preadv, so it holds no bytes of a caller.
type sysPreadv struct{ iovs []unix.Iovec }

// preadv reads into iovs at file offset at in one preadv.
func (s *sysPreadv) preadv(fd uintptr, iovs [][]byte, at int64) (int, error) {
	s.iovs = s.iovs[:0]
	for _, b := range iovs {
		iov := unix.Iovec{Base: unsafe.SliceData(b)}
		iov.SetLen(len(b))
		s.iovs = append(s.iovs, iov)
	}
	const longBits = unix.SizeofLong * 8
	n, _, errno := unix.Syscall6(
		unix.SYS_PREADV,
		fd,
		uintptr(unsafe.Pointer(unsafe.SliceData(s.iovs))),
		uintptr(len(s.iovs)),
		uintptr(at),
		uintptr(uint64(at)>>(longBits-1)>>1),
		0,
	)
	clear(s.iovs)
	if errno != 0 {
		return 0, errno
	}
	return int(n), nil
}
