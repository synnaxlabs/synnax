// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pebblekv

import (
	"os"

	pebblev1 "github.com/cockroachdb/pebble"
	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/cockroachdb/pebble/v2/vfs/atomicfs"
	vfsv1 "github.com/cockroachdb/pebble/vfs"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/errors"
)

// Exists reports whether dirname holds a Pebble database, also one in a format that
// this Pebble cannot open. It returns false when there is no directory at dirname.
func Exists(dirname string, fs vfs.FS) (bool, error) {
	manifest, err := atomicfs.ReadMarker(fs, dirname, "manifest")
	if err != nil {
		return false, errors.Skip(err, os.ErrNotExist)
	}
	if manifest != "" {
		return true, nil
	}
	return namesCurrent(dirname, fs)
}

// namesCurrent reports whether dirname has a CURRENT file, in which the oldest
// databases name their manifest. They have no markers.
func namesCurrent(dirname string, fs vfs.FS) (bool, error) {
	_, err := fs.Stat(fs.PathJoin(dirname, "CURRENT"))
	return err == nil, errors.Skip(err, os.ErrNotExist)
}

// RequiresMigration reports whether the Pebble database in dirname has a format that
// Pebble v2 cannot open. It returns false when dirname holds no database.
func RequiresMigration(dirname string, fs vfs.FS) (bool, error) {
	dbDesc, err := pebble.Peek(dirname, fs)
	if err != nil {
		return false, errors.Skip(err, os.ErrNotExist)
	}
	// Peek reports the default format for the oldest databases, for a directory that
	// holds no database, and for a database that lost its format marker. With no
	// CURRENT file, Pebble v1 makes a new database over the tables of the last one. A
	// migrated database keeps a CURRENT file that names no manifest, so Pebble v1 fails
	// on it before it writes.
	if dbDesc.FormatMajorVersion == pebble.FormatDefault {
		return namesCurrent(dirname, fs)
	}
	return !dbDesc.FormatMajorVersion.IsSupported() &&
		uint64(dbDesc.FormatMajorVersion) < uint64(pebble.FormatNewest), nil
}

// Migrate upgrades the Pebble database in dirname to the newest Pebble v2 format. It
// first upgrades a database that Pebble v2 cannot open through Pebble v1.
func Migrate(dirname string, ins alamos.Instrumentation) error {
	dbDesc, err := pebble.Peek(dirname, vfs.Default)
	if err != nil {
		return err
	}
	log := NewLogger(ins)
	ev1 := pebblev1.MakeLoggingEventListener(log)
	if uint64(dbDesc.FormatMajorVersion) < uint64(pebble.FormatMinSupported) {
		oldDB, err := pebblev1.Open(dirname, &pebblev1.Options{
			FS:            vfsv1.Default,
			Logger:        log,
			EventListener: &ev1,
		})
		if err != nil {
			return err
		}
		if err := oldDB.RatchetFormatMajorVersion(pebblev1.FormatNewest); err != nil {
			return err
		}
		if err := oldDB.Close(); err != nil {
			return err
		}
	}

	ev := pebble.MakeLoggingEventListener(log)
	db, err := pebble.Open(dirname, &pebble.Options{
		FS:                 vfs.Default,
		FormatMajorVersion: pebble.FormatNewest,
		Logger:             log,
		EventListener:      &ev,
	})
	if err != nil {
		return err
	}
	return db.Close()
}
