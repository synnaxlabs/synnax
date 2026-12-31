// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain

import (
	"encoding/binary"
	"io"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// SearchStamps returns where stamp falls among the rising index stamps of size bytes in
// r: the first position that holds stamp as both lower and upper, or the positions
// before and after it.
func SearchStamps(
	r io.ReaderAt,
	size telem.Size,
	stamp telem.TimeStamp,
) (lower, upper int64, err error) {
	at, found, err := FirstStamp(r, 0, telem.Bit64.SampleCount(size), stamp)
	if err != nil || found {
		return at, at, err
	}
	return at - 1, at, nil
}

// FirstStamp returns the first position in [lo, hi) of the rising index stamps in r
// that holds stamp or a later one, or hi when none does, and whether it holds stamp. It
// reads one stamp at each step of a binary search.
func FirstStamp(
	r io.ReaderAt,
	lo, hi int64,
	stamp telem.TimeStamp,
) (at int64, found bool, err error) {
	buf := make([]byte, telem.Bit64)
	for lo < hi {
		mid := lo + (hi-lo)/2
		n, err := r.ReadAt(buf, int64(telem.Bit64.Size(mid)))
		if err != nil {
			return 0, false, err
		}
		if n != len(buf) {
			return 0, false, errors.Newf(
				"read of a stamp at position %d returned %d bytes", mid, n,
			)
		}
		if midTS := telem.TimeStamp(binary.LittleEndian.Uint64(buf)); midTS < stamp {
			lo = mid + 1
		} else {
			found = found || midTS == stamp
			hi = mid
		}
	}
	return lo, found, nil
}
