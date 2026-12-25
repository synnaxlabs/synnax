// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

// Package manager installs the management tool of the Core, which shows the state of
// the Core in the tray or the menu bar. The Core embeds the tool, so an update of the
// Core also updates the tool.
package manager

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/synnaxlabs/x/errors"
)

const (
	// verbRegister makes the tool add itself to the programs of the computer, and to
	// the programs that start at a login. Its argument is the path of the installed
	// tool.
	verbRegister   = "register"
	verbUnregister = "unregister"
	callTimeout    = 30 * time.Second
	// quitTimeout is how long an open tool can take to see that its files are gone.
	quitTimeout      = 10 * time.Second
	quitPollInterval = 100 * time.Millisecond
)

// Tool is the management tool on a computer.
type Tool struct {
	// FS holds the archive of the tool. A development build has none.
	FS fs.FS
	// Dir is the folder that holds the tool.
	Dir string
	// Staging is a folder on the same disk as Dir, for the tool before it is in Dir and
	// for an old one. The Core starts the tool from here with its own rights, so only
	// an administrator may change the folder. Every administrator account can change
	// /Applications with no password.
	Staging string
}

// Update makes the installed tool the one in FS when their versions differ, in either
// direction. It does nothing when FS has no tool. A tool that is open stays open, and
// its old files go at a later Update.
//
// The tool registers itself before it moves to Dir. So when Update fails, the old tool
// stays, and the next Update tries again.
func (t Tool) Update(ctx context.Context) (err error) {
	version, err := archiveVersion(t.FS)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = t.clean(); err != nil {
		return err
	}
	installed, err := os.ReadFile(filepath.Join(t.Dir, filepath.FromSlash(versionPath)))
	if errors.Skip(err, fs.ErrNotExist) != nil {
		return err
	}
	if strings.TrimSpace(string(installed)) == version {
		return nil
	}
	defer func() { err = errors.Combine(err, t.clean()) }()
	staged, err := t.stage()
	if err != nil {
		return err
	}
	if err = t.call(ctx, staged, verbRegister); err != nil {
		return err
	}
	return t.replace(staged)
}

// hasArchive reports whether FS has a tool.
func (t Tool) hasArchive() (bool, error) {
	_, err := fs.Stat(t.FS, archivePath)
	return err == nil, errors.Skip(err, fs.ErrNotExist)
}

// Installed reports whether the computer has the tool, or files that a Remove which
// failed left. It is false when FS has no tool.
func (t Tool) Installed() (bool, error) {
	if ok, err := t.hasArchive(); !ok || err != nil {
		return false, err
	}
	for _, path := range []string{
		filepath.Join(t.Dir, filepath.FromSlash(programPath)),
		filepath.Join(t.Dir, filepath.FromSlash(versionPath)),
		t.Staging,
	} {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			return err == nil, err
		}
	}
	return false, nil
}

// Remove removes the tool from the computer, and waits until an open tool closes. It
// does nothing when FS has no tool. After a failure, another Remove finishes the work.
// An open tool stays open until its files are gone, so a person can ask it for that.
//
// A tool that cannot start cannot take itself off the programs that start at a login.
// Remove then writes a warning to out and removes the files, because the Core never
// waits for the tool.
func (t Tool) Remove(ctx context.Context, out io.Writer) error {
	if ok, err := t.hasArchive(); !ok || err != nil {
		return err
	}
	staged, err := t.stage()
	if err != nil {
		return err
	}
	if err = t.call(ctx, staged, verbUnregister); err != nil {
		if _, err = fmt.Fprintf(
			out,
			"Warning: the management tool can still be in the list of programs that "+
				"start at a login: %v\n",
			err,
		); err != nil {
			return err
		}
	}
	if err = t.moveAside(staged); err != nil {
		return err
	}
	return t.removeStaging(ctx)
}

// moveAside moves the installed file or folder of each entry in the folder staged to
// Staging, and removes Dir when it is empty then. The version comes after the program,
// so an open tool stays open when a move fails.
func (t Tool) moveAside(staged string) error {
	entries, err := os.ReadDir(staged)
	if err != nil {
		return err
	}
	aside, err := os.MkdirTemp(t.Staging, "old")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err = errors.Skip(os.Rename(
			filepath.Join(t.Dir, entry.Name()),
			filepath.Join(aside, entry.Name()),
		), fs.ErrNotExist); err != nil {
			return err
		}
	}
	left, err := os.ReadDir(t.Dir)
	if err != nil || len(left) > 0 {
		return errors.Skip(err, fs.ErrNotExist)
	}
	return os.Remove(t.Dir)
}

// removeStaging removes Staging. Windows refuses that while a tool in it is open.
func (t Tool) removeStaging(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, quitTimeout)
	defer cancel()
	for {
		err := os.RemoveAll(t.Staging)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.Wrap(
				err,
				"failed to delete the files of the management tool. Close it if it is "+
					"open",
			)
		case <-time.After(quitPollInterval):
		}
	}
}

// clean empties Staging, except for the files of a tool that is open.
func (t Tool) clean() error {
	// Windows denies the removal of a program that is open.
	return errors.Skip(os.RemoveAll(t.Staging), fs.ErrPermission)
}

// stage unpacks the archive to a new folder in Staging.
func (t Tool) stage() (string, error) {
	if err := os.MkdirAll(t.Staging, 0o700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(t.Staging, "new")
	if err != nil {
		return "", err
	}
	if err = unpack(t.FS, dir); err != nil {
		return "", errors.Wrap(err, "failed to unpack the management tool")
	}
	return dir, nil
}

// call starts the tool in the folder staged with a verb, and waits until it exits.
func (t Tool) call(ctx context.Context, staged, verb string) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	out, err := exec.CommandContext(
		ctx,
		filepath.Join(staged, filepath.FromSlash(programPath)),
		verb,
		filepath.Join(t.Dir, filepath.FromSlash(programPath)),
	).CombinedOutput()
	return errors.Wrapf(
		err,
		"the management tool did not %s itself: %s",
		verb,
		strings.TrimSpace(string(out)),
	)
}

// replace moves the files in the folder staged to Dir. It moves each old file aside
// first, because Windows can rename a program that is open but not replace it. The
// version comes after the program, so an open tool that sees a new version starts the
// new program.
func (t Tool) replace(staged string) error {
	if err := os.MkdirAll(t.Dir, 0o755); err != nil {
		return err
	}
	aside, err := os.MkdirTemp(t.Staging, "old")
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(staged)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		installed := filepath.Join(t.Dir, entry.Name())
		old := filepath.Join(aside, entry.Name())
		if err = errors.Skip(os.Rename(installed, old), fs.ErrNotExist); err != nil {
			return err
		}
		if err = os.Rename(filepath.Join(staged, entry.Name()), installed); err != nil {
			return errors.Combine(
				err,
				errors.Skip(os.Rename(old, installed), fs.ErrNotExist),
			)
		}
	}
	return nil
}
