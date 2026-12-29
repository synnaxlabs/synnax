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
	"path/filepath"

	"github.com/synnaxlabs/x/errors"
)

// ErrDataMissing is returned when the folder of the data is not there, such as while
// its disk is not connected.
var ErrDataMissing = errors.New("data missing")

// CheckData returns ErrDataMissing when the service must not make the data folder data,
// because an empty one would hide data that is elsewhere: the folder above it does not
// exist, or last, the last move or nil, left the data in it.
func CheckData(data string, last *Move) error {
	needed := filepath.Dir(data)
	if last != nil && data == last.home() {
		needed = data
	}
	if _, err := os.Stat(needed); errors.Is(err, os.ErrNotExist) {
		return errors.Mark(
			errors.Newf("the data folder %s is not there", data), ErrDataMissing,
		)
	}
	// The start tells every other problem with the folder.
	return nil
}

// home returns the folder that holds the data.
func (m Move) home() string {
	if m.Phase == MovePhaseDone {
		return m.To
	}
	return m.From
}

// Ended reports whether m has its result.
func (m Move) Ended() bool {
	return m.Phase == MovePhaseDone || m.Phase == MovePhaseFailed
}

// CheckMove returns an error while a process moves the data of the Core with the state
// folder dir. A move whose process is gone does not count.
func CheckMove(dir string) error {
	move, err := ReadMove(dir)
	if err != nil || move == nil || move.Ended() {
		return err
	}
	if live, err := move.Live(); err != nil || !live {
		return err
	}
	return errors.Newf("a move of the data to %s is in progress", move.To)
}
