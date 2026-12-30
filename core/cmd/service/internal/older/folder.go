// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package older

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/synnaxlabs/synnax/cmd/listener"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// folder is a folder with the stores of a Core.
type folder struct {
	candidate
	info    fs.FileInfo
	written time.Time
	// size is nil when it is not known.
	size *telem.Size
	lock lock
	// problem is what this computer could not find out about the Core of the folder.
	problem error
}

// lock is the lock of the key-value store. A Core of any release holds it while it
// works with the data, also one of another user, whose process the person cannot read.
type lock struct {
	// process is nil when the system does not tell who holds the lock.
	process *uint32
	held    bool
}

func (f *folder) running() bool { return f.lock.held || f.process != nil }

// isAt reports whether path leads to f. A folder that the person cannot reach is not
// f, which this process reached.
func (f *folder) isAt(path string) bool {
	info, err := os.Stat(path)
	return err == nil && os.SameFile(info, f.info)
}

func (f *folder) record() installation.OlderData {
	var listen *string
	if f.settings != nil {
		listen = new(listener.Addresses(f.settings.Viper))
	}
	return installation.OlderData{
		Path:    f.path,
		Size:    f.size,
		Written: telem.NewTimeStamp(f.written),
		Running: f.running(),
		Listen:  listen,
	}
}

// look returns what the folder at from.path holds, without its size, or nil when that
// is not the data of a Core. The error says what look could not read, also beside a
// folder.
func (c Config) look(ctx context.Context, from candidate) (*folder, error) {
	f, err := within(ctx, c.AccessTimeout, func(context.Context) (*folder, error) {
		return openFolder(from)
	})
	if f == nil || err != nil {
		return nil, err
	}
	kv := filepath.Join(from.path, "kv")
	f.lock, err = within(ctx, c.AccessTimeout, func(context.Context) (lock, error) {
		return readLock(filepath.Join(kv, "LOCK"))
	})
	return f, err
}

// weigh adds the size of the files in f, and when the last write to one was. Its error
// has the mark errSlow when that takes too long.
func (c Config) weigh(ctx context.Context, f *folder) error {
	used, err := within(ctx, c.Timeout, func(ctx context.Context) (usage, error) {
		return measure(ctx, f.path)
	})
	if err != nil {
		return err
	}
	f.size = &used.size
	if used.written.After(f.written) {
		f.written = used.written
	}
	return nil
}

// openFolder returns nil when the folder at from.path does not have the stores of a
// Core.
func openFolder(from candidate) (*folder, error) {
	info, err := os.Stat(from.path)
	if err != nil {
		return nil, errors.Skip(err, fs.ErrNotExist)
	}
	if !info.IsDir() {
		return nil, nil
	}
	f := &folder{candidate: from, info: info}
	for _, store := range []string{"cesium", "kv"} {
		info, err = os.Stat(filepath.Join(from.path, store))
		if err != nil {
			return nil, errors.Skip(err, fs.ErrNotExist)
		}
		if !info.IsDir() {
			return nil, nil
		}
		f.written = info.ModTime()
	}
	return f, nil
}

type usage struct {
	size telem.Size
	// written is when the last write to a file was.
	written time.Time
}

// measure returns the size of the files in the folder at path.
func measure(ctx context.Context, path string) (used usage, err error) {
	// WalkDir does not follow a link.
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return usage{}, err
	}
	err = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var info fs.FileInfo
		if err == nil && !d.IsDir() {
			info, err = d.Info()
		}
		if err != nil {
			// A Core that runs removes files.
			return errors.Skip(err, fs.ErrNotExist)
		}
		if info == nil {
			return nil
		}
		used.size += telem.Size(info.Size())
		if info.ModTime().After(used.written) {
			used.written = info.ModTime()
		}
		return nil
	})
	if err != nil {
		return usage{}, err
	}
	return used, nil
}
