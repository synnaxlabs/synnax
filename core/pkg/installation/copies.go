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
	"bytes"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
)

const (
	logCopy    = "synnax.log"
	configCopy = "config.yaml"
)

// CopyPaths are the paths of the files that a Copies writes.
type CopyPaths struct {
	// Config is the path of the copy of the config file.
	Config string
	// Log is the path of the copy of the log.
	Log string
	// CrashLog is the path of the copy of the crash log.
	CrashLog string
}

// FindCopies returns the paths of the copies in the state folder dir. No file has to be
// there. The paths are empty when the folder of a Core is not there, or when a user
// made it.
func FindCopies(dir string) (CopyPaths, error) {
	if ok, err := trusted(dir, true); err != nil || !ok {
		return CopyPaths{}, err
	}
	return copyPaths(dir), nil
}

func copyPaths(dir string) CopyPaths {
	return CopyPaths{
		Config:   filepath.Join(dir, configCopy),
		Log:      filepath.Join(dir, logCopy),
		CrashLog: filepath.Join(dir, CrashLogFile),
	}
}

// CopiesConfig says what a Copies copies, and to where.
type CopiesConfig struct {
	// Dir is the state folder. Open creates it, and sets its access.
	//
	// [REQUIRED]
	Dir string
	// ConfigPath is the path of the config file of the Core.
	//
	// [REQUIRED]
	ConfigPath string
	// CrashLogPath is the path of the crash log.
	//
	// [OPTIONAL] - Empty when the Core keeps none.
	CrashLogPath string
}

// Copies writes to the state folder what each user of the computer can read about a
// Core whose own files are closed: the end of its log, its last crash log, and its
// config file. It removes each secret of the config file from them.
//
// The zero value is ready to use. Copies keeps the log entries that it gets before Open
// in memory, so the caller must call Open. Copies is safe for concurrent use.
type Copies struct {
	mu struct {
		sync.Mutex
		// early holds the entries from before Open.
		early  []byte
		opened bool
		// log is nil before Open, after Close, and when there is no copy of the log.
		log     *os.File
		size    int64
		secrets redactor
	}
}

var _ io.Writer = (*Copies)(nil)

// Open writes the copies of the config file and of the crash log, and adds the entries
// from now on to the copy of the log. When it cannot read the config file, it does not
// know the secrets, so it writes no copy and removes the old ones of those two files.
func (c *Copies) Open(cfg CopiesConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	early := c.mu.early
	c.mu.early, c.mu.opened = nil, true
	if err := secureDir(cfg.Dir); err != nil {
		return err
	}
	paths := copyPaths(cfg.Dir)
	config, err := os.ReadFile(filepath.Clean(cfg.ConfigPath))
	if err == nil {
		config, c.mu.secrets, err = redactConfig(config)
	}
	if err != nil {
		return errors.Combine(err, errors.Combine(
			xfs.RemoveFile(paths.Config),
			xfs.RemoveFile(paths.CrashLog),
		))
	}
	return errors.Combine(
		c.openLog(paths.Log, early),
		errors.Combine(
			replace(paths.Config, config),
			c.copyCrashLog(cfg.CrashLogPath, paths.CrashLog),
		),
	)
}

func (c *Copies) openLog(path string, early []byte) error {
	f, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_RDWR, filePerm)
	if err != nil {
		return err
	}
	size, err := f.Seek(0, io.SeekEnd)
	if err == nil {
		// The permission mask of the Core removes the access of other users to a new
		// file.
		err = errors.Combine(f.Chmod(filePerm), xfs.OwnByAdmins(path))
	}
	if err != nil {
		return errors.Combine(err, f.Close())
	}
	c.mu.log, c.mu.size = f, size
	return c.write(early)
}

func (c *Copies) copyCrashLog(from, to string) error {
	crash, err := ReadLog(from, MaxLogCopy)
	if err != nil || len(crash) == 0 {
		return errors.Combine(err, xfs.RemoveFile(to))
	}
	return replace(to, c.mu.secrets.redact(crash))
}

// Write adds an entry to the copy of the log.
func (c *Copies) Write(entry []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.mu.opened {
		c.mu.early = append(c.mu.early, entry...)
	} else if c.mu.log != nil {
		if err := c.write(entry); err != nil {
			return 0, err
		}
	}
	return len(entry), nil
}

func (c *Copies) write(entries []byte) error {
	n, err := c.mu.log.Write(c.mu.secrets.redact(entries))
	c.mu.size += int64(n)
	if err != nil || c.mu.size <= 2*MaxLogCopy {
		return err
	}
	return c.shrink()
}

// shrink removes the oldest entries from the copy of the log. It keeps the file,
// because a new one would again need the access of other users.
func (c *Copies) shrink() error {
	// One more byte shows whether the first entry is whole.
	end := make([]byte, MaxLogCopy+1)
	if _, err := c.mu.log.ReadAt(end, c.mu.size-int64(len(end))); err != nil {
		return err
	}
	end, _ = wholeLines(end, MaxLogCopy)
	if _, err := c.mu.log.WriteAt(end, 0); err != nil {
		return err
	}
	if err := c.mu.log.Truncate(int64(len(end))); err != nil {
		return err
	}
	var err error
	c.mu.size, err = c.mu.log.Seek(0, io.SeekEnd)
	return err
}

// Close closes the copy of the log, which gets no later entry.
func (c *Copies) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mu.early, c.mu.opened = nil, true
	log := c.mu.log
	c.mu.log = nil
	if log == nil {
		return nil
	}
	return log.Close()
}

// replace replaces the file at path in the state folder with one that holds data and
// that all users can read.
func replace(path string, data []byte) error {
	if err := xfs.ReplaceFile(path, bytes.NewReader(data), filePerm); err != nil {
		return err
	}
	// secureDir deletes a file that another account owns.
	return xfs.OwnByAdmins(path)
}
