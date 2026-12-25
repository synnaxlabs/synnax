// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

// Live reports whether the process that wrote s still runs. The ID alone does not tell,
// because the operating system gives the ID of a process that ended to a new one.
func (s State) Live() (bool, error) {
	started, running, err := processStart(s.Process)
	return running && started == s.Started, err
}
