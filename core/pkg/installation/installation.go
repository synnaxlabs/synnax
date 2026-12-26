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
	"context"
	"os"

	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/synnax/pkg/version"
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

// OldVersion returns the version of the binary that the last update replaced, or an
// empty string when there is none.
func (i Installation) OldVersion(ctx context.Context) (string, error) {
	if _, err := os.Stat(i.Old()); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return version.OfBinary(ctx, i.Old())
}

// OldFor returns OldVersion when that binary is the Core of a backup with version v.
// For
// a backup of storage.UnknownVersion, that is a binary older than the installed one.
// Otherwise OldFor returns an empty string.
func (i Installation) OldFor(ctx context.Context, v string) (string, error) {
	if i.Binary == "" {
		return "", nil
	}
	old, err := i.OldVersion(ctx)
	if err != nil || old == "" {
		return "", err
	}
	if v != storage.UnknownVersion {
		if old != v {
			return "", nil
		}
		return old, nil
	}
	current, err := version.OfBinary(ctx, i.Binary)
	if err != nil || version.Compare(old, current) >= 0 {
		return "", err
	}
	return old, nil
}

// RemoveUpdate removes the last update from the state folder dir, and the binary of an
// update that waits. It does nothing when there is none.
func (i Installation) RemoveUpdate(dir string) error {
	if err := remove(dir, updateFile); err != nil {
		return err
	}
	return errors.Skip(os.Remove(i.Waiting()), os.ErrNotExist)
}
