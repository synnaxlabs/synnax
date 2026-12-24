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
	"os"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// Live reports whether the process that wrote s still runs. The ID alone does not tell,
// because the operating system gives the ID of a process that ended to a new one.
func (s State) Live() (bool, error) { return live(s.Process, s.Started) }

// Live reports whether the updater that wrote u still runs.
func (u Update) Live() (bool, error) { return live(u.Process, u.Started) }

func live(id uint32, started telem.TimeStamp) (bool, error) {
	at, running, err := processStart(id)
	return running && at == started, err
}

// thisProcess returns the ID of this process, and when it started.
func thisProcess() (uint32, telem.TimeStamp, error) {
	id := uint32(os.Getpid())
	started, running, err := processStart(id)
	if err != nil {
		return 0, 0, err
	}
	if !running {
		return 0, 0, errors.Newf("failed to find the process %d of the Core", id)
	}
	return id, started, nil
}
