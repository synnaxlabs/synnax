// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service

import (
	"os"
	"strconv"

	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
)

func requireAdministrator() error {
	if os.Geteuid() != 0 {
		return errors.New("run this command as root")
	}
	return nil
}

// stateDir returns an empty path, because the Core has no state folder on Linux.
func stateDir() string { return "" }

// maxJournalLines is how much of the journal readLog asks for. The entries in 10 MB of
// log are fewer.
const maxJournalLines = 200_000

// readLog returns the end of the log in the file at path, or in the journal of the
// service when path is empty, up to limit bytes.
func readLog(path string, limit int) ([]byte, error) {
	if path != "" {
		return installation.ReadLog(path, limit)
	}
	out, err := run(
		"journalctl",
		"--unit", name,
		"--lines", strconv.Itoa(maxJournalLines),
		"--output", "short-iso",
		"--no-pager",
	)
	return installation.LastLines([]byte(out), limit), err
}
