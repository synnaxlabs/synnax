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
	"encoding/json/v2"
	"os"
	"path/filepath"
	"time"

	"github.com/synnaxlabs/x/errors"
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
	if dir == "" {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var v T
	if err = json.Unmarshal(data, &v); err != nil {
		return nil, errors.Wrapf(err, "failed to read %s", name)
	}
	if err = v.Validate(); err != nil {
		return nil, errors.Wrapf(err, "failed to read %s", name)
	}
	return &v, nil
}

const (
	tempSuffix     = ".tmp"
	renameAttempts = 5
	renameInterval = 20 * time.Millisecond
)

// write replaces the file name in dir with v. A reader gets the old file or the new
// one, never a part of one. The temporary file is new and in dir, so it takes the
// access of dir.
func write[T content](dir, name string, v T) (err error) {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, name)
	temp := path + tempSuffix
	if err = os.Remove(temp); errors.Skip(err, os.ErrNotExist) != nil {
		return err
	}
	if err = writeNew(temp, data); err != nil {
		return errors.Combine(err, errors.Skip(os.Remove(temp), os.ErrNotExist))
	}
	// Windows refuses the rename while a reader has the old file open.
	for range renameAttempts {
		if err = os.Rename(temp, path); err == nil {
			return nil
		}
		time.Sleep(renameInterval)
	}
	return errors.Combine(err, os.Remove(temp))
}

// writeNew writes data to a new file at path that all users can read.
func writeNew(path string, data []byte) (err error) {
	const mode = 0o644
	f, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	if _, err = f.Write(data); err != nil {
		return err
	}
	// The permission mask of the Core removes the access of other users.
	if err = f.Chmod(mode); err != nil {
		return err
	}
	return f.Sync()
}
