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
)

// Installation is the Core that a service runs on this computer.
type Installation struct {
	// Binary is the path of the Core binary that the service runs.
	Binary string
	// Data is the data directory of the Core that the service runs.
	Data string
}

// Old returns the path of the binary that the last update replaced.
func (i Installation) Old() string { return i.Binary + ".old" }

// New returns the path of the binary that an update checks before it installs it.
func (i Installation) New() string { return i.Binary + ".new" }

// Waiting returns the path of the binary of an update that waits.
func (i Installation) Waiting() string { return i.Binary + ".waiting" }

// RemoveUpdate removes the last update from the state folder dir, and the binary of an
// update that waits. It does nothing when there is none.
func (i Installation) RemoveUpdate(dir string) error {
	if err := remove(dir, updateFile); err != nil {
		return err
	}
	return errors.Skip(os.Remove(i.Waiting()), os.ErrNotExist)
}
