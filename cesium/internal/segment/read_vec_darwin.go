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

// sysIovecs holds nothing: unix.Preadv builds the iovec list of each preadv.
type sysIovecs struct{}

// preadv reads into v.iovs at file offset v.at. It returns true, so RawConn.Read never
// waits for the poller, which a regular file does not use.
func (v *vecRead) preadv(fd uintptr) bool {
	v.n, v.err = unix.Preadv(int(fd), v.iovs, v.at)
	return true
}
