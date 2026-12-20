// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build linux || darwin

package segment

import (
	"io"
	"syscall"

	"golang.org/x/sys/unix"
)

// maxVecBlocks bounds the blocks of one preadv. A block takes up to two iovecs, its
// bytes and the trailer before it, so one preadv stays under the IOV_MAX of 1024.
const maxVecBlocks = 500

// readVectored reads the stream bytes of p at stream offset off of s, which cross more
// than one block, from r in one preadv per maxVecBlocks blocks, with each trailer read
// into a scratch buffer. It reads through v, or through a new vecRead when v is nil. It
// returns false when r is not a syscall.Conn or a read fails or comes up short, and the
// caller then reads block by block, which reports the error. The RawConn holds the file
// open for each preadv, so a racing Close cannot hand the read a reused descriptor.
func (s *Committed) readVectored(v *vecRead, r io.ReaderAt, p []byte, off int64) bool {
	c, ok := r.(syscall.Conn)
	if !ok {
		return false
	}
	if v == nil {
		v = &vecRead{}
	}
	if v.conn != c {
		rc, err := c.SyscallConn()
		if err != nil {
			return false
		}
		v.conn, v.rc = c, rc
	}
	if v.read == nil {
		v.read = v.preadv
	}
	t := v.scratch[:s.trailer()]
	for len(p) > 0 {
		want := 0
		v.iovs, v.at = v.iovs[:0], s.FileOffset(off)
		for blocks := 0; len(p) > 0 && blocks < maxVecBlocks; blocks++ {
			size := min(int(BlockSize-off%BlockSize), len(p))
			if blocks > 0 && len(t) > 0 {
				v.iovs = append(v.iovs, t)
				want += len(t)
			}
			v.iovs = append(v.iovs, p[:size])
			want += size
			p, off = p[size:], off+int64(size)
		}
		err := v.rc.Read(v.read)
		clear(v.iovs)
		if err != nil || v.err != nil || v.n != want {
			return false
		}
	}
	return true
}

// vecRead holds the iovecs of a preadv and its result. A Reader keeps one across its
// reads, so later reads of the same file reuse its iovec list and its RawConn.
type vecRead struct {
	scratch [variableTrailer]byte
	// iovs is cleared after each preadv, so a kept vecRead holds no bytes of a caller.
	iovs [][]byte
	// conn is the file that rc reads.
	conn syscall.Conn
	rc   syscall.RawConn
	// read is preadv bound to the vecRead, made once, so a read passes no new func.
	read func(uintptr) bool
	at   int64
	n    int
	err  error
}

// reset drops the file that v reads, so a pooled Reader does not keep it.
func (v *vecRead) reset() { v.conn, v.rc = nil, nil }

// preadv reads into v.iovs at file offset v.at. It returns true, so RawConn.Read never
// waits for the poller, which a regular file does not use.
func (v *vecRead) preadv(fd uintptr) bool {
	v.n, v.err = unix.Preadv(int(fd), v.iovs, v.at)
	return true
}
