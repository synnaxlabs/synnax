// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage

import (
	"context"
	"hash/maphash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sync"
	"time"

	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/sync/errgroup"
)

const (
	// copyWorkers is how many files a Copy copies at once. Syncs that wait at the same
	// time share one flush of the drive on macOS, so small files take less time.
	copyWorkers = 4
	// partSize is the size of the parts of a file that a Copy compares and writes.
	partSize = 1 << 20
	// timeStep is the longest step of the time of a change in the file systems that a
	// Core can use, which is the one of FAT and exFAT. Two changes in one step give a
	// file the same time.
	timeStep = 2 * time.Second
)

// CopyConfig is the configuration of a Copy.
type CopyConfig struct {
	// From is the data directory. It must exist.
	//
	// [REQUIRED]
	From string
	// To is the directory that gets the copy. It must exist, and be empty.
	//
	// [REQUIRED]
	To string
	// DiskReserve is the free space that the copy leaves on its disk.
	//
	// [OPTIONAL] - Defaults to the free space at which a Core stops saving.
	DiskReserve *telem.Size
	// OnProgress is called while an update copies, with the bytes that the update
	// copied and all that it copies. Its calls do not overlap, and the first count
	// never falls.
	//
	// [OPTIONAL]
	OnProgress func(copied, total telem.Size)
}

var _ config.Config[CopyConfig] = CopyConfig{}

var defaultCopyConfig = CopyConfig{OnProgress: func(_, _ telem.Size) {}}

// Override implements config.Config.
func (c CopyConfig) Override(other CopyConfig) CopyConfig {
	c.From = override.String(c.From, other.From)
	c.To = override.String(c.To, other.To)
	c.DiskReserve = override.Nil(c.DiskReserve, other.DiskReserve)
	c.OnProgress = override.Nil(c.OnProgress, other.OnProgress)
	return c
}

// Validate implements config.Config.
func (c CopyConfig) Validate() error {
	v := validate.New()
	v.NotEmptyString("from", c.From)
	v.NotEmptyString("to", c.To)
	v.NotNil("on_progress", c.OnProgress)
	return v.Error()
}

// Copy copies a data directory while a Core works on it. Each Update brings the copy
// closer to the data, and Finish completes it once the Core stopped. Both return an
// error before the copy takes the free space to keep. A Copy leaves out the lock files,
// which only a Core makes. It is not safe for concurrent use.
type Copy struct {
	cfg CopyConfig
	// from opens files on Windows so that the Core can still rename and remove them.
	// os.Open does not.
	from, to *os.Root
	// files and dirs are what the copy holds, by their slash paths.
	files map[string]copiedFile
	dirs  set.Set[string]
	// seed makes the hashes of the parts.
	seed maphash.Seed
}

// copiedFile is a file of the data as it was before the copy read it. The zero value is
// a file whose copy did not end.
type copiedFile struct {
	size     int64
	modified time.Time
	// read is when the copy began to read the file.
	read time.Time
	// parts has the hash of each part of the file, in order.
	parts []uint64
}

// matches reports whether the file still has the content that the copy read.
func (f copiedFile) matches(now fs.FileInfo) bool {
	return f.size == now.Size() && f.modified.Equal(now.ModTime()) &&
		f.modified.Before(f.read.Add(-timeStep))
}

// OpenCopy returns a Copy that holds nothing yet. The caller must close it. OpenCopy
// returns validate.ErrValidation when the disk has no room for the copy, and when the
// data holds a link, because the target of a link can be on another disk.
func OpenCopy(cfgs ...CopyConfig) (_ *Copy, err error) {
	cfg, err := config.New(defaultCopyConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	c := &Copy{
		cfg:   cfg,
		files: make(map[string]copiedFile),
		dirs:  make(set.Set[string]),
		seed:  maphash.MakeSeed(),
	}
	defer func() {
		if err != nil {
			err = errors.Combine(err, c.Close())
		}
	}()
	if c.from, err = os.OpenRoot(cfg.From); err != nil {
		return nil, err
	}
	if c.to, err = os.OpenRoot(cfg.To); err != nil {
		return nil, err
	}
	data, err := scan(c.from)
	if err != nil {
		return nil, err
	}
	if err = c.checkRoom(data.size); err != nil {
		return nil, err
	}
	return c, nil
}

// Close releases the two directories. It leaves the copy as it is.
func (c *Copy) Close() error {
	var err error
	for _, root := range []*os.Root{c.from, c.to} {
		if root != nil {
			err = errors.Join(err, root.Close())
		}
	}
	return err
}

func (c *Copy) checkRoom(size telem.Size) error {
	return CheckRoom(c.cfg.To, size, c.cfg.DiskReserve)
}

// CheckRoom returns validate.ErrValidation when the disk of the folder dir has no room
// for size more bytes and the free space to keep. A nil reserve means the free space at
// which a Core stops saving.
func CheckRoom(dir string, size telem.Size, reserve *telem.Size) error {
	usage, err := vfs.Default.GetDiskUsage(dir)
	if err != nil {
		return errors.Wrapf(err, "failed to read the free space of %s", dir)
	}
	free := telem.Size(usage.AvailBytes)
	if need := size + telem.Size(diskReserve(reserve, usage)); free < need {
		return validate.Errorf(
			"the disk has too little free space. The data and the free space to keep "+
				"need %s on the disk of %s, which has %s free",
			need, dir, free,
		)
	}
	return nil
}

// Update copies the parts of each file that changed since the last Update, and removes
// from the copy what the Core removed. It syncs the copy, and returns how much it
// wrote. The copy stays incomplete while a Core works on the data. An Update that fails
// can run again.
func (c *Copy) Update(ctx context.Context) (telem.Size, error) {
	return c.update(ctx, false)
}

// Finish locks the data, so that no Core opens it before the caller closes the result,
// and completes the copy. It returns an error that matches ErrLocked while a Core works
// on the data.
func (c *Copy) Finish(ctx context.Context) (io.Closer, error) {
	lock, err := acquireLock(c.cfg.From, vfs.Default)
	if err != nil {
		return nil, err
	}
	if _, err = c.update(ctx, true); err != nil {
		return nil, errors.Combine(err, lock.Close())
	}
	return lock, nil
}

// update is Update. With locked, no Core works on the data, so a file that is gone
// before update reads it is an error.
func (c *Copy) update(ctx context.Context, locked bool) (telem.Size, error) {
	data, err := scan(c.from)
	if err != nil {
		return 0, err
	}
	// changed holds each directory of the copy whose entries changed.
	changed := make(set.Set[string])
	if err = c.remove(data, changed); err != nil {
		return 0, err
	}
	for _, dir := range data.dirs {
		if c.dirs.Contains(dir.name) {
			continue
		}
		if err = c.to.Mkdir(dir.name, dir.mode|xfs.UserRWX); err != nil {
			return 0, err
		}
		c.dirs.Add(dir.name)
		changed.Add(dir.name, path.Dir(dir.name))
	}
	copied, err := c.copyFiles(ctx, data, changed, locked)
	if err != nil {
		return 0, err
	}
	for dir := range changed {
		if err = xfs.Default.SyncDir(c.pathInCopy(dir)); err != nil {
			return 0, err
		}
	}
	return copied, nil
}

// remove removes from the copy what data does not hold.
func (c *Copy) remove(data contents, changed set.Set[string]) error {
	for name := range c.files {
		if _, ok := data.files[name]; ok {
			continue
		}
		if err := c.to.Remove(name); errors.Skip(err, fs.ErrNotExist) != nil {
			return err
		}
		delete(c.files, name)
		changed.Add(path.Dir(name))
	}
	kept := make(set.Set[string], len(data.dirs))
	for _, dir := range data.dirs {
		kept.Add(dir.name)
	}
	for name := range c.dirs {
		if kept.Contains(name) {
			continue
		}
		if err := c.to.RemoveAll(name); err != nil {
			return err
		}
		c.dirs.Remove(name)
		changed.Remove(name)
		if parent := path.Dir(name); parent == "." || kept.Contains(parent) {
			changed.Add(parent)
		}
	}
	return nil
}

// copyFiles copies the files of data that the copy does not hold as they are now.
func (c *Copy) copyFiles(
	ctx context.Context,
	data contents,
	changed set.Set[string],
	locked bool,
) (telem.Size, error) {
	var (
		names []string
		total telem.Size
		// mu guards the fields below, c.files, and changed.
		mu            sync.Mutex
		read, written telem.Size
	)
	for name, info := range data.files {
		if last, ok := c.files[name]; !ok || !last.matches(info) {
			names = append(names, name)
			total += telem.Size(info.Size())
		}
	}
	c.cfg.OnProgress(0, total)
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(copyWorkers)
	for _, name := range names {
		group.Go(func() error {
			from, err := c.from.Open(name)
			if errors.Is(err, fs.ErrNotExist) && !locked {
				return nil
			}
			if err != nil {
				return errors.Wrapf(err, "failed to copy %s", name)
			}
			mu.Lock()
			last := c.files[name]
			// The next update must not trust a copy that does not end.
			c.files[name] = copiedFile{}
			mu.Unlock()
			copied, err := c.copyFile(ctx, name, from, last.parts, func(n, wrote int) {
				mu.Lock()
				defer mu.Unlock()
				read += telem.Size(n)
				written += telem.Size(wrote)
				c.cfg.OnProgress(min(read, total), total)
			})
			if err = errors.Combine(err, from.Close()); err != nil {
				return errors.Wrapf(err, "failed to copy %s", name)
			}
			mu.Lock()
			defer mu.Unlock()
			if last.parts == nil {
				changed.Add(path.Dir(name))
			}
			c.files[name] = copied
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return 0, err
	}
	return written, nil
}

// copyFile makes the file name of the copy hold what from holds, and syncs it. The copy
// has the parts with the hashes last. A Core writes only to a few parts of a large
// file, but not always at its end, so copyFile reads each part and writes those that
// differ. It calls onPart after each part with the count of the bytes that it read and
// wrote.
func (c *Copy) copyFile(
	ctx context.Context,
	name string,
	from *os.File,
	last []uint64,
	onPart func(read, wrote int),
) (copied copiedFile, err error) {
	copied.read = time.Now()
	info, err := from.Stat()
	if err != nil {
		return copiedFile{}, err
	}
	to, err := xfs.Default.Open(c.pathInCopy(name), os.O_CREATE|os.O_WRONLY)
	if err != nil {
		return copiedFile{}, err
	}
	defer func() {
		if err = errors.Combine(err, to.Close()); err != nil {
			copied = copiedFile{}
		}
	}()
	copied.size, copied.modified = info.Size(), info.ModTime()
	copied.parts = make([]uint64, 0, (copied.size+partSize-1)/partSize)
	// A Core can add to the file faster than the copy reads it. The next update copies
	// what it adds.
	src := io.LimitReader(from, copied.size)
	part := make([]byte, min(partSize, copied.size))
	for at := int64(0); ; {
		if err = ctx.Err(); err != nil {
			return copied, err
		}
		n, err := io.ReadFull(src, part)
		if errors.Skip(err, io.ErrUnexpectedEOF, io.EOF) != nil {
			return copied, err
		}
		if n == 0 {
			// The Core can have cut the file since the last update, or since the start
			// of this one.
			return copied, errors.Combine(to.Truncate(at), to.Sync())
		}
		wrote := 0
		i, hash := len(copied.parts), maphash.Bytes(c.seed, part[:n])
		if i >= len(last) || last[i] != hash {
			// The Core and other programs fill the disk during a copy that takes hours.
			// Each worker writes one part before its next check.
			if err = c.checkRoom(copyWorkers * partSize); err != nil {
				return copied, err
			}
			if wrote, err = to.WriteAt(part[:n], at); err != nil {
				return copied, err
			}
		}
		copied.parts = append(copied.parts, hash)
		at += int64(n)
		onPart(n, wrote)
	}
}

func (c *Copy) pathInCopy(name string) string {
	return filepath.Join(c.cfg.To, filepath.FromSlash(name))
}

// contents are the directories and files of the data.
type contents struct {
	// dirs has each directory before what it holds.
	dirs  []dataDir
	files map[string]fs.FileInfo
	size  telem.Size
}

type dataDir struct {
	name string
	mode fs.FileMode
}

// scan lists the data in root. What the Core removes during the scan can be missing.
func scan(root *os.Root) (contents, error) {
	data := contents{files: make(map[string]fs.FileInfo)}
	err := fs.WalkDir(root.FS(), ".", func(
		name string,
		entry fs.DirEntry,
		err error,
	) error {
		if name == "." {
			return err
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if path.Base(name) == lockFile && !entry.IsDir() {
			return nil
		}
		// Windows does not keep the size and the time in the entry of an open file up
		// to date.
		info, err := root.Lstat(name)
		if err != nil {
			return errors.Skip(err, fs.ErrNotExist)
		}
		switch {
		case info.IsDir():
			data.dirs = append(data.dirs, dataDir{name: name, mode: info.Mode().Perm()})
		case info.Mode().IsRegular():
			data.files[name] = info
			data.size += telem.Size(info.Size())
		default:
			return validate.Errorf(
				"%s is a link or a special file, which a copy of the data cannot hold",
				filepath.Join(root.Name(), filepath.FromSlash(name)),
			)
		}
		return nil
	})
	if err != nil {
		return contents{}, err
	}
	return data, nil
}
