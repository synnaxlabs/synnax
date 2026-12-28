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
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"path"
	"uuid"

	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"go.uber.org/zap"
)

// checkpointsDir is the directory in the key-value store that holds a copy of the store
// for each backup that WriteBackup makes at the moment. The store can be on a disk of
// its own, and a copy shares the files of the store only on the same disk. The store
// can be at the top of that disk, so the name must be one that no person uses there.
const checkpointsDir = "synnax-kv.checkpoints"

// WriteBackup writes a new backup of the metadata to w while the Layer is in use. The
// backup is a tar archive of the key-value store and of the file that holds the version
// of the data, and holds no telemetry. It has every change that was stored before the
// call. It also holds every credential of the Core, so only an administrator may get
// it.
//
// Writes go on during the call. While w is slow, the disk keeps the files of the store
// that the backup still needs. WriteBackup writes nothing and returns ErrDiskFull, with
// the space that it needs, when the disk has no room for a second copy of the store.
// When it fails later, the archive in w is not complete.
func (s *Layer) WriteBackup(ctx context.Context, w io.Writer) error {
	return s.checkpoints.write(ctx, w)
}

// checkpoints makes the backups of a data directory in use.
type checkpoints struct {
	cfg  LayerConfig
	db   *pebble.DB
	kvFS vfs.FS
	fs   xfs.FS
}

// clear removes the checkpoints that a crash left.
func (c checkpoints) clear() { c.remove(c.path()) }

// remove deletes dir. It only logs a failure, because the next open tries again, and an
// error here would cut a backup that is complete.
func (c checkpoints) remove(dir string) {
	if err := c.kvFS.RemoveAll(dir); err != nil {
		c.cfg.L.Warn(
			"failed to remove the files of a backup, so they use disk space until "+
				"the next start",
			zap.String("path", dir),
			zap.Error(err),
		)
	}
}

func (c checkpoints) path() string {
	return c.kvFS.PathJoin(c.cfg.Dirname, kvDir, checkpointsDir)
}

// checkRoom returns ErrDiskFull when a second copy of the store would take its disk
// below the reserve. A backup takes that much when the store rewrites its files while a
// client reads slowly, and the Core stops when a write of the store finds a full disk.
// The check reserves nothing, so it cannot see what other writes take during the
// backup.
func (c checkpoints) checkRoom() error {
	usage, err := c.kvFS.GetDiskUsage(c.kvFS.PathJoin(c.cfg.Dirname, kvDir))
	if errors.Is(err, vfs.ErrUnsupported) {
		return nil
	}
	if err != nil {
		return err
	}
	needed := diskReserve(c.cfg, usage) + c.db.Metrics().DiskSpaceUsage()
	if usage.AvailBytes < needed {
		return backupRoomError{needed: needed, available: usage.AvailBytes}
	}
	return nil
}

func (c checkpoints) write(ctx context.Context, w io.Writer) error {
	if err := c.checkRoom(); err != nil {
		return err
	}
	dir := c.kvFS.PathJoin(c.path(), uuid.New().String())
	if err := c.db.Checkpoint(dir); err != nil {
		return err
	}
	defer c.remove(dir)
	files, err := c.kvFS.List(dir)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(w)
	if err = writeDir(tw, kvDir); err != nil {
		return err
	}
	for _, file := range files {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = c.writeKVFile(tw, dir, file); err != nil {
			return err
		}
	}
	if err = c.writeVersion(tw); err != nil {
		return err
	}
	return tw.Close()
}

func (c checkpoints) writeKVFile(tw *tar.Writer, dir, name string) (err error) {
	f, err := c.kvFS.Open(c.kvFS.PathJoin(dir, name), vfs.SequentialReadsOption)
	if err != nil {
		return err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	return writeFile(tw, path.Join(kvDir, name), info.Size(), f)
}

// writeVersion writes the version file, when a Core recorded a version.
func (c checkpoints) writeVersion(tw *tar.Writer) error {
	version, err := xfs.ReadFile(c.fs, path.Join(c.cfg.Dirname, versionFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return writeFile(
		tw,
		versionFile,
		int64(len(version)),
		bytes.NewReader(version),
	)
}
