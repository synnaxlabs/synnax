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

	"golang.org/x/sys/unix"
)

// maxVecBlocks bounds the blocks of one preadv, under the IOV_MAX of 1024 iovecs.
const maxVecBlocks = 500

// readVectored reads the stream bytes of p at stream offset off of s, which cross more
// than one block, from r in one preadv per maxVecBlocks blocks, with each trailer read
// into a scratch buffer. It returns false when r has no file descriptor or a read comes
// up short, and the caller then reads block by block, which reports the error.
func (s *Committed) readVectored(r io.ReaderAt, p []byte, off int64) bool {
	f, ok := r.(interface{ Fd() uintptr })
	if !ok {
		return false
	}
	fd := int(f.Fd())
	var scratch [variableTrailer]byte
	t := scratch[:s.trailer()]
	var arr [16][]byte
	for len(p) > 0 {
		iovs, at, want := arr[:0], s.FileOffset(off), 0
		for blocks := 0; len(p) > 0 && blocks < maxVecBlocks; blocks++ {
			n := min(int(BlockSize-off%BlockSize), len(p))
			if blocks > 0 && len(t) > 0 {
				iovs = append(iovs, t)
				want += len(t)
			}
			iovs = append(iovs, p[:n])
			want += n
			p, off = p[n:], off+int64(n)
		}
		if n, err := unix.Preadv(fd, iovs, at); err != nil || n != want {
			return false
		}
	}
	return true
}
