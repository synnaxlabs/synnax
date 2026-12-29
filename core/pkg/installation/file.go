// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package installation holds what a Core that runs as a service tells its own
// computer: its state in core.json, the hold of an administrator in hold.json, the last
// update in update.json, the last move of its data in move.json, and copies of its log,
// its crash log, and its config file. They are files in the state folder, which every
// user of the computer can read and only administrators can write. No file holds a
// secret or a sample. The package also gives the log of the Core and a support file.
package installation

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"time"

	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

const (
	stateFile  = "core.json"
	holdFile   = "hold.json"
	updateFile = "update.json"
	moveFile   = "move.json"
)

// ReadState returns the last state that the Core wrote to the state folder dir, or nil
// when it holds none. The Core that wrote it can be gone: see State.Live.
func ReadState(dir string) (*State, error) { return read[State](dir, stateFile) }

// WriteConsoleUpdates sets the setting for updates from the Console in the last state
// in the state folder dir, for a Core that does not run. A Core that runs writes its
// state itself, so WriteConsoleUpdates then changes nothing.
func WriteConsoleUpdates(dir string, on bool) error {
	return changeLast(dir, func(s *State) { s.ConsoleUpdates = on })
}

// RemoveSetup removes the first setup from the last state in the state folder dir, as
// WriteConsoleUpdates changes a setting.
func RemoveSetup(dir string) error {
	return changeLast(dir, func(s *State) { s.Setup = nil })
}

// changeLast changes the last state in the state folder dir when no Core runs.
func changeLast(dir string, change func(*State)) error {
	s, err := ReadState(dir)
	if err != nil || s == nil {
		return err
	}
	if live, err := s.Live(); err != nil || live {
		return err
	}
	change(s)
	return secureAndWrite(dir, stateFile, *s)
}

// ReadHold returns the hold in the state folder dir, or nil when no administrator holds
// the Core.
func ReadHold(dir string) (*Hold, error) { return read[Hold](dir, holdFile) }

// WriteHold stores h in the state folder dir, which it creates if it does not exist.
func WriteHold(dir string, h Hold) error { return secureAndWrite(dir, holdFile, h) }

// RemoveHold removes the hold from the state folder dir. It does nothing when dir holds
// none.
func RemoveHold(dir string) error { return remove(dir, holdFile) }

// ReadUpdate returns the last update in the state folder dir, or nil when it holds
// none. The process that wrote it can be gone.
func ReadUpdate(dir string) (*Update, error) { return read[Update](dir, updateFile) }

// WriteUpdate stores u in the state folder dir, which it creates if it does not exist.
// It names this process as the one of the updater, and sets the time of the write.
func WriteUpdate(dir string, u Update) error {
	var err error
	if u.Process, u.Started, err = thisProcess(); err != nil {
		return err
	}
	u.Updated = telem.NewTimeStamp(time.Now())
	return secureAndWrite(dir, updateFile, u)
}

// ReadMove returns the last move of the data in the state folder dir, or nil when it
// holds none. The process that wrote it can be gone: see Move.Live.
func ReadMove(dir string) (*Move, error) { return read[Move](dir, moveFile) }

// WriteMove stores m in the state folder dir, which it creates if it does not exist. It
// names this process as the one that moves the data, and sets the time of the write.
func WriteMove(dir string, m Move) error {
	var err error
	if m.Process, m.Started, err = thisProcess(); err != nil {
		return err
	}
	m.Updated = telem.NewTimeStamp(time.Now())
	return secureAndWrite(dir, moveFile, m)
}

// RemoveMove removes the last move of the data from the state folder dir. It does
// nothing when dir holds none.
func RemoveMove(dir string) error { return remove(dir, moveFile) }

type content interface {
	State | Hold | Update | Move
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

func remove(dir, name string) error {
	return xfs.RemoveFile(filepath.Join(dir, name))
}

// secureAndWrite is write for a process that did not secure the folder dir before.
func secureAndWrite[T content](dir, name string, v T) error {
	if err := v.Validate(); err != nil {
		return err
	}
	if err := secureDir(dir); err != nil {
		return err
	}
	return write(dir, name, v)
}

// filePerm lets all users read a file.
const filePerm = 0o644

// write replaces the file name in dir with v.
func write[T content](dir, name string, v T) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return replace(filepath.Join(dir, name), data)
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
