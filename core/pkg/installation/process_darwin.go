// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

import (
	"time"

	"github.com/synnaxlabs/x/telem"
	"golang.org/x/sys/unix"
)

// processStart returns when the process with the given ID started, or false when none
// runs. Any user can read it for every process.
func processStart(id uint32) (telem.TimeStamp, bool, error) {
	// One read tells both, so a process that ends at any time gives no error.
	found, err := unix.SysctlKinfoProcSlice("kern.proc.pid", int(id))
	if err != nil || len(found) == 0 {
		return 0, false, err
	}
	started := found[0].Proc.P_starttime
	// The state files hold the start in whole milliseconds.
	return telem.NewTimeStamp(time.UnixMilli(
		started.Sec*1000 + int64(started.Usec)/1000,
	)), true, nil
}
