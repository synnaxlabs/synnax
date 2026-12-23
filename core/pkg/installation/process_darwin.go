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
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"golang.org/x/sys/unix"
)

// processStart returns when the process with the given ID started, or false when none
// runs. Any user can read it for every process.
func processStart(id uint32) (telem.TimeStamp, bool, error) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", int(id))
	// The call returns no bytes for a process that does not exist.
	if errors.Is(err, unix.EIO) || errors.Is(err, unix.ESRCH) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return telem.TimeStamp(info.Proc.P_starttime.Nano()), true, nil
}
