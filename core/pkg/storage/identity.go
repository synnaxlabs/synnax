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
	"encoding/binary"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/kv/pebblekv"
	"github.com/synnaxlabs/x/query"
	"go.uber.org/zap"
)

var (
	// ErrConverted marks a warning of the error handler: the time-series data is on the
	// pointer log, and the next undo goes back to the old layout, so it loses the
	// telemetry written after the update that converted. Storage reports it at each
	// start while it holds.
	ErrConverted = errors.New("an undo goes back to before the conversion")
	// ErrUnread marks a warning of the error handler: the conversion could not read old
	// time-series files or channel directories, so their samples are not in the pointer
	// log. The message names each one.
	ErrUnread = errors.New("the conversion left old time-series files unread")
	// ErrMovedAside marks a warning of the error handler: the Cesium directory holds
	// files of an earlier conversion that an undo moved aside. The message names their
	// suffixes. Storage reports it at each start while the files stay.
	ErrMovedAside = errors.New("files of an earlier conversion are aside")
)

// identityRefusal is the text of a refused open, whose time-series files belong to a
// database other than the one the metadata store records.
const identityRefusal = "the telemetry files belong to a database other than the one " +
	"that the metadata store records. Stop the Core. After an undo of an update, run " +
	"`synnax repair --convert`: it moves the files of the new storage layout aside, " +
	"and the next start converts the old files again. After a lost or restored " +
	"metadata store, or a start on another telemetry directory, run " +
	"`synnax repair --adopt`: it keeps the files"

// identityKey is the key of the Cesium database identity in the key-value store, 8
// bytes little endian. It is a raw key, not a Gorp record, since it names the Cesium
// files of this Core. Every undo restores the store, so it rolls the key back with it.
var identityKey = []byte("cesium.identity")

// readIdentity returns the Cesium database identity that db holds, or 0 when it holds
// none.
func readIdentity(db kv.DB) (uint64, error) {
	b, closer, err := db.Get(identityKey)
	if errors.Is(err, query.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if len(b) != 8 {
		err = errors.Newf("the Cesium identity has %d bytes, not 8", len(b))
		return 0, errors.Combine(err, closer.Close())
	}
	id := binary.LittleEndian.Uint64(b)
	if err = closer.Close(); err != nil {
		return 0, err
	}
	return id, nil
}

// writeIdentity stores id as the Cesium database identity in db.
func writeIdentity(ctx context.Context, db kv.DB, id uint64) error {
	return db.Set(ctx, identityKey, binary.LittleEndian.AppendUint64(nil, id))
}

// storedIdentity returns the Cesium database identity that the metadata store in
// directory dir of fs holds, or 0 when it holds none. It opens the store read-only and
// takes no lock file, so it adds or changes no file of the store, and keeps the format
// that an older Core reads. The caller holds the lock on the data directory.
func storedIdentity(
	fs vfs.FS,
	dir string,
	ins alamos.Instrumentation,
) (uint64, error) {
	// Pebble v2 does not open a store in an older format, and no Core that stores the
	// identity wrote one.
	old, err := pebblekv.RequiresMigration(dir, fs)
	if err != nil || old {
		return 0, err
	}
	db, err := openReadOnly(fs, dir, ins)
	if err != nil {
		return 0, err
	}
	id, err := readIdentity(db)
	if err = errors.Combine(err, db.Close()); err != nil {
		return 0, err
	}
	return id, nil
}

// openReadOnly opens the metadata store in directory dir of fs. It keeps the log of the
// store in memory, so it writes no file, and a disk that fails cannot block it.
func openReadOnly(
	fs vfs.FS,
	dir string,
	ins alamos.Instrumentation,
) (kv.DB, error) {
	logger := pebblekv.NewLogger(ins)
	db, err := pebble.Open(dir, &pebble.Options{
		FS:               unlockedFS{FS: fs},
		Logger:           logger,
		ErrorIfNotExists: true,
		ReadOnly:         true,
	})
	if err != nil {
		return nil, errors.Wrapf(err, "failed to open the metadata store in %s", dir)
	}
	return pebblekv.Wrap(db, pebblekv.Config{Logger: logger}), nil
}

// changeStore opens the metadata store in directory dir of fs, runs change on it, and
// closes it. The caller holds the lock on the data directory, and has no Layer open.
func changeStore(
	fs vfs.FS,
	dir string,
	ins alamos.Instrumentation,
	change func(store kv.DB) error,
) error {
	logger := pebblekv.NewLogger(ins)
	db, err := pebble.Open(dir, &pebble.Options{
		FS:               fs,
		Logger:           logger,
		ErrorIfNotExists: true,
		// The next Core compacts the store.
		DisableAutomaticCompactions: true,
	})
	if err != nil {
		return errors.Wrapf(err, "failed to open the metadata store in %s", dir)
	}
	store := pebblekv.Wrap(db, pebblekv.Config{Logger: logger})
	return errors.Join(change(store), store.Close())
}

// unlockedFS takes no lock file. A Restore copies each file of the store of a backup,
// so a lock file that an open made there would replace the one of the live store.
type unlockedFS struct{ vfs.FS }

// Lock implements vfs.FS.
func (unlockedFS) Lock(string) (io.Closer, error) { return io.NopCloser(nil), nil }

// convertAgain moves aside the files of the pointer log in the Cesium directory of fs,
// which an undo of an earlier update left and Cesium refused as another database or as
// damaged, then opens Cesium again, which converts the old files again. Call it only
// inside an update that converts and has not committed, when db held no identity before
// the first open: no committed database then wrote those files, and the Core served
// nothing from them since the update started.
func convertAgain(
	ctx context.Context,
	cfg LayerConfig,
	fs xfs.FS,
	db kv.DB,
	backups *Backups,
) (*cesium.DB, error) {
	ts, err := fs.Sub(path.Join(cfg.Dirname, cesiumDir))
	if err != nil {
		return nil, err
	}
	suffix, err := cesium.UndoPointerLog(ts)
	if err != nil {
		return nil, errors.Wrap(
			err,
			"failed to move aside the files of the pointer log",
		)
	}
	cfg.L.Warn(
		"moved aside the files of an earlier conversion, which an undo of an earlier "+
			"update left, to convert the old time-series files again",
		zap.String("suffix", suffix),
	)
	return openTS(ctx, cfg, fs, db, backups)
}

// reportConversion sends the error handler of cfg the warnings of the conversion at
// this start: that the next undo of backups loses telemetry, each old file that the
// open, as id reports, left unread, and the suffixes of the files that an undo moved
// aside in the Cesium directory of fs. It logs a failed check, so the start goes on.
// backups is nil for data in memory. On the old layout, id names no database, and no
// undo loses telemetry.
func reportConversion(
	cfg LayerConfig,
	backups *Backups,
	fs xfs.FS,
	id cesium.Identity,
) {
	if backups != nil && id.DB != 0 {
		if lost, err := backups.undoRestoresOldLayout(); err != nil {
			cfg.L.Warn(
				"failed to check whether an undo loses telemetry",
				zap.Error(err),
			)
		} else if lost {
			cfg.report(errors.Mark(
				errors.New(
					"the next undo goes back to before the conversion of the "+
						"telemetry files, so it loses the telemetry written since",
				),
				ErrConverted,
			))
		}
	}
	if suffixes, err := undoneSuffixes(cfg, fs); err != nil {
		cfg.L.Warn("failed to list the files that an undo moved aside", zap.Error(err))
	} else if len(suffixes) > 0 {
		cfg.report(errors.Mark(
			errors.Newf(
				"the names of the files that an undo moved aside end with %s",
				strings.Join(suffixes, " or "),
			),
			ErrMovedAside,
		))
	}
	reportUnread(cfg, id.Unread)
}

// undoneSuffixes returns the suffixes of the files that an undo moved aside in the
// Cesium directory of fs.
func undoneSuffixes(cfg LayerConfig, fs xfs.FS) ([]string, error) {
	ts, err := fs.Sub(path.Join(cfg.Dirname, cesiumDir))
	if err != nil {
		return nil, err
	}
	return cesium.UndoneSuffixes(ts)
}

// reportUnread sends the error handler of cfg the old files and channel directories
// that a conversion left unread.
func reportUnread(cfg LayerConfig, unread []cesium.UnreadFile) {
	if len(unread) == 0 {
		return
	}
	files := make([]string, len(unread))
	for i, f := range unread {
		switch {
		case f.Cause != nil:
			files[i] = fmt.Sprintf(
				"the directory %s (channel %d, skipped: %v)",
				f.Name,
				f.Channel,
				f.Cause,
			)
		// An unread index file has no time range: its pointers are unread.
		case f.TimeRange.IsZero():
			files[i] = fmt.Sprintf(
				"%s (channel %d, time range unknown)",
				f.Name,
				f.Channel,
			)
		default:
			files[i] = fmt.Sprintf(
				"%s (channel %d, from %s to %s)",
				f.Name,
				f.Channel,
				f.TimeRange.Start,
				f.TimeRange.End,
			)
		}
	}
	cfg.report(errors.Mark(
		errors.Newf(
			"the conversion left these files unread: %s",
			strings.Join(files, "; "),
		),
		ErrUnread,
	))
}
