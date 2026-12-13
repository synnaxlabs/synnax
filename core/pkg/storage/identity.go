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
	"path"
	"strings"

	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
	"go.uber.org/zap"
)

var (
	// ErrConverted marks a warning of the error handler: the open converted the
	// time-series data to the pointer log, so an undo of the update loses the
	// telemetry written after it.
	ErrConverted = errors.New("converted the time-series data to the pointer log")
	// ErrUnread marks a warning of the error handler: the conversion could not read old
	// time-series files, so their samples are not in the pointer log. The message names
	// each file.
	ErrUnread = errors.New("the conversion left old time-series files unread")
	// ErrConvertedAgain marks a warning of the error handler: inside an update that
	// converts, the open found the files of an earlier conversion that an undo of an
	// earlier update left, moved them aside, and converted the old files again. The
	// message names the suffix of the moved files.
	ErrConvertedAgain = errors.New("converted the time-series data again")
)

// identityRefusal is the text of a refused open, whose time-series files belong to a
// database other than the one the metadata store records.
const identityRefusal = "the time-series files belong to a database other than the " +
	"one that the metadata store records. Stop the Core, then run " +
	"'synnax repair --convert' after an undo of an update, which moves the files of " +
	"the pointer log aside and converts the old files again, or 'synnax repair " +
	"--adopt' after a lost or restored metadata store, which keeps the files"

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
	var id uint64
	if len(b) == 8 {
		id = binary.LittleEndian.Uint64(b)
	} else {
		err = errors.Newf("the Cesium identity has %d bytes, not 8", len(b))
	}
	return id, errors.Combine(err, closer.Close())
}

// writeIdentity stores id as the Cesium database identity in db.
func writeIdentity(ctx context.Context, db kv.DB, id uint64) error {
	return db.Set(ctx, identityKey, binary.LittleEndian.AppendUint64(nil, id))
}

// convertAgain moves aside the files of the pointer log in the Cesium directory of fs,
// which an undo of an earlier update left and Cesium refused as another database, then
// opens Cesium again, which converts the old files again. Call it only inside an update
// that converts and has not committed: the Core served nothing from those files since
// the update started, so the move loses nothing that this update wrote.
func convertAgain(
	ctx context.Context,
	cfg LayerConfig,
	fs xfs.FS,
	held uint64,
) (*cesium.DB, error) {
	ts, err := fs.Sub(path.Join(cfg.Dirname, cesiumDir))
	if err != nil {
		return nil, err
	}
	undone, err := cesium.UndoPointerLog(ts)
	if err != nil {
		return nil, errors.Wrap(
			err,
			"failed to move aside the files of the pointer log",
		)
	}
	cfg.L.Warn(
		"moved aside the files of an earlier conversion, which an undo of an earlier "+
			"update left, to convert the old time-series files again",
		zap.String("suffix", undoneSuffix(undone)),
	)
	db, err := openTS(ctx, cfg, fs, held)
	if err != nil {
		return nil, err
	}
	cfg.report(errors.Mark(
		errors.Newf(
			"moved the files of an earlier conversion aside with the suffix %s",
			undoneSuffix(undone),
		),
		ErrConvertedAgain,
	))
	return db, nil
}

// undoneSuffix returns the suffix that cesium.UndoPointerLog gives the files of the
// database whose identity is id.
func undoneSuffix(id uint64) string { return fmt.Sprintf(".%016x.undone", id) }

// reportConversion sends the warnings of a conversion that id reports to the error
// handler of cfg.
func reportConversion(cfg LayerConfig, id cesium.Identity) {
	if !id.Converted {
		return
	}
	cfg.report(errors.Mark(
		errors.New("converted the time-series files to the pointer log"),
		ErrConverted,
	))
	if len(id.Unread) == 0 {
		return
	}
	files := make([]string, len(id.Unread))
	for i, f := range id.Unread {
		// An unread index file has no time range: its pointers are unread.
		if f.TimeRange.IsZero() {
			files[i] = fmt.Sprintf(
				"%s (channel %d, time range unknown)",
				f.Name,
				f.Channel,
			)
		} else {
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
		errors.Newf("left these files unread: %s", strings.Join(files, "; ")),
		ErrUnread,
	))
}
