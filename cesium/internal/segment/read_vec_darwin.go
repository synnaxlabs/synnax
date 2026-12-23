// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package segment

import "golang.org/x/sys/unix"

// sysPreadv holds nothing: unix.Preadv builds the iovec list of each preadv.
type sysPreadv struct{}

// preadv reads into iovs at file offset at in one preadv.
func (sysPreadv) preadv(fd uintptr, iovs [][]byte, at int64) (int, error) {
	return unix.Preadv(int(fd), iovs, at)
}
