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
	"io/fs"
	"syscall"
	"time"

	"github.com/shirou/gopsutil/v4/process"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// processStart returns when the process with the given ID started, or false when none
// runs. Any user can read it for every process.
func processStart(id uint32) (telem.TimeStamp, bool, error) {
	p, err := process.NewProcess(int32(id))
	if errors.Is(err, process.ErrorProcessNotRunning) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	created, err := p.CreateTime()
	// The process can end after NewProcess finds it.
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return telem.NewTimeStamp(time.UnixMilli(created)), true, nil
}
