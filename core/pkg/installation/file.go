// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package installation holds what a Core that runs as a service tells its own
// computer: its state in core.json, and the hold of an administrator in hold.json. Both
// are files in the state folder, which every user of the computer can read and only
// administrators can write. No file holds a secret or a sample.
package installation

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"time"

	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
)

const (
	stateFile = "core.json"
	holdFile  = "hold.json"
)

// ReadState returns the last state that the Core wrote to the state folder dir, or nil
// when it holds none. The Core that wrote it can be gone: see State.Live.
func ReadState(dir string) (*State, error) { return read[State](dir, stateFile) }

// ReadHold returns the hold in the state folder dir, or nil when no administrator holds
// the Core.
func ReadHold(dir string) (*Hold, error) { return read[Hold](dir, holdFile) }

// WriteHold stores h in the state folder dir, which it creates if it does not exist.
func WriteHold(dir string, h Hold) error {
	if err := h.Validate(); err != nil {
		return err
	}
	if err := secureDir(dir); err != nil {
		return err
	}
	return write(dir, holdFile, h)
}

// RemoveHold removes the hold from the state folder dir. It does nothing when dir holds
// none.
func RemoveHold(dir string) error {
	err := os.Remove(filepath.Join(dir, holdFile))
	return errors.Skip(err, os.ErrNotExist)
}

type content interface {
	State | Hold
	Validate() error
}

func read[T content](dir, name string) (*T, error) {
	if ok, err := trusted(dir, true); err != nil || !ok {
		return nil, err
	}
	path := filepath.Join(dir, name)
	data, err := readFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var v T
	if err = json.Unmarshal(data, &v); err != nil {
		return nil, errors.Wrapf(err, "failed to read %s", path)
	}
	if err = v.Validate(); err != nil {
		return nil, errors.Wrapf(err, "failed to read %s", path)
	}
	return &v, nil
}

const (
	readAttempts = 10
	readInterval = 20 * time.Millisecond
)

// readFile returns the content of the file at path. It waits for a write that replaces
// the file at that moment.
func readFile(path string) ([]byte, error) {
	for range readAttempts - 1 {
		data, err := os.ReadFile(filepath.Clean(path))
		if !isBeingReplaced(err) {
			return data, err
		}
		time.Sleep(readInterval)
	}
	return os.ReadFile(filepath.Clean(path))
}

// filePerm lets all users read a file.
const filePerm = 0o644

// write replaces the file name in dir with v.
func write[T content](dir, name string, v T) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, name)
	if err = xfs.ReplaceFile(path, bytes.NewReader(data), filePerm); err != nil {
		return err
	}
	// secureDir deletes a file that another account owns.
	return xfs.OwnByAdmins(path)
}

// overwrite writes v into the file name in dir, which needs no space for a second file.
// A reader can get a part of v, and so can the file when the write stops partway.
func overwrite[T content](dir, name string, v T) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, name)
	if err = os.WriteFile(path, data, filePerm); err != nil {
		return err
	}
	// The permission mask of the Core removes the access of other users to a new file.
	if err = os.Chmod(path, filePerm); err != nil {
		return err
	}
	return xfs.OwnByAdmins(path)
}
