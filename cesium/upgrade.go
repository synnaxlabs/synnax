// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"context"

	"github.com/synnaxlabs/cesium/internal/upgrade"
	"github.com/synnaxlabs/cesium/internal/write"
	xfs "github.com/synnaxlabs/x/io/fs"
)

// UnusedStamps returns, for each of clocks, how many of its stored stamps time no
// stored sample of another key. It counts the durable samples from their records alone,
// in one pass for all of clocks, and reads no sample. A stamp whose data a delete
// removed counts, and so does each stamp of a clock that no key uses. A part that it
// cannot read goes to the error handler, and each clock that the part can name stays
// out of the counts. While the recovery entry of Open is pending, it returns the cause.
// It returns ErrDBClosed after Close, and the error of ctx when ctx ends first.
func (db *DB) UnusedStamps(
	ctx context.Context,
	clocks []ChannelKey,
) (map[ChannelKey]int64, error) {
	db.guard.Check()
	return write.UnusedStamps(ctx, db.engine, clocks)
}

// CopyUnusedStamps writes each stamp of clock that UnusedStamps counts to the key to,
// in rising order, and returns how many it wrote. The samples of to are their own
// stamps. It writes a stamp that clock holds twice once, and none that a crash of an
// older release left unwritten, so the result can be below the count of UnusedStamps.
// The copy is durable when CopyUnusedStamps returns. With no such stamp, it writes
// nothing.
//
// After an error or a crash, to can hold the first part of the copy. The next call then
// goes on after the last stamp of to, so it writes no stamp twice. It returns an error
// that wraps ErrPartReadFailed when it cannot read a part that can name clock or to,
// one that wraps validate.ErrValidation when to holds samples that are not their own
// stamps, the cause while the recovery entry of Open is pending, ErrDBClosed after
// Close, and the error of ctx when ctx ends first. No writer or delete of clock, of a
// key that it times, or of to can run meanwhile.
func (db *DB) CopyUnusedStamps(
	ctx context.Context,
	clock, to ChannelKey,
) (int64, error) {
	db.guard.Check()
	return write.CopyUnusedStamps(ctx, db.writers, clock, to)
}

// MetaFiles returns the paths in fs of the metadata files of every channel of the
// database in fs. A copy of these files is a backup of the old layout without
// telemetry. No DB may be open on fs.
func MetaFiles(fs xfs.FS) ([]string, error) {
	return upgrade.MetaFiles(fs)
}

// HoldsPointerLog reports whether fs holds a database of the pointer log: a head, also
// an incomplete one, or a part or a segment file whose heads and logs are lost. Any
// other root is on the old layout: a backup of a root on the pointer log holds no file
// of fs, and its restore leaves fs as it is. No DB may be open on fs.
func HoldsPointerLog(fs xfs.FS) (bool, error) {
	return upgrade.HoldsPointerLog(fs)
}

// RestoreMeta puts the metadata files in backup, at the paths that MetaFiles returns,
// back into the database in fs, and keeps the telemetry. It first renames each file of
// the pointer log layout in fs to <name>.<identity>.undone, with the identity of its
// database in hex, or the next value up when an earlier undo has those names. So the
// old layout opens fs again and a later restore keeps these files. It then removes the
// files of each channel whose delete has not finished, so a channel that backup knows
// comes back with no data. As Open does, it keeps the files of such a channel that a
// kept channel names as its index. It moves the directory of each channel that backup
// has no metadata for into the directory orphans in fs, which it creates when needed.
// It then clears the deletes. Its changes are durable when it returns, and a power loss
// before then loses no channel. No DB may be open on fs.
func RestoreMeta(
	fs, backup xfs.FS,
	orphans string,
	opts ...UndoOption,
) (err error) {
	return upgrade.RestoreMeta(fs, backup, orphans, opts...)
}

// UndoPointerLog renames each file of the pointer log layout in fs, also of a kind that
// only a newer version knows, to <name>.<identity>.undone, so the old layout opens fs
// again and the next Open on the pointer log converts the old layout again. When files
// of an earlier undo take the identity of the database, it takes the next identity up
// that no file takes. It returns the suffix that it gave the files. It renames the
// files of the channel directories, then those of the root, then the file it read the
// identity from, and syncs each directory after its renames. So an undo that a crash
// cuts short reads the same identity again from that file, and takes the same suffix
// again. No DB may be open on fs.
func UndoPointerLog(fs xfs.FS) (string, error) {
	return upgrade.UndoPointerLog(fs, func(int, int) {})
}

// RemoveConversion removes the files that an UndoPointerLog of fs would rename, when a
// conversion of the old layout made all of them, and reports whether it did. Call it
// only when nothing wrote to the database since the conversion, so the old files hold
// each of its samples. id is the identity that the conversion had its caller store, or
// 0 when it stored none. The files are those of the conversion in two cases:
//
//   - id is not 0, and the newest head that passes its checks names id, or no head
//     passes. A conversion removes each earlier head and log before it draws id.
//   - The files are only channel files, and log 1 with no frame, so the conversion
//     stopped before it had its caller store an identity.
//
// It removes nothing when an UndoPointerLog of these files stopped before its end, and
// it keeps the files of each earlier undo. It removes the files in the order of
// UndoPointerLog, so a RemoveConversion that a crash cuts short can run again. No DB
// may be open on fs.
func RemoveConversion(fs xfs.FS, id uint64, opts ...UndoOption) (bool, error) {
	return upgrade.RemoveConversion(fs, id, opts...)
}

// RootIdentity returns the identity of the database whose files the root of fs holds:
// the one that the newest head that passes its checks names, which an Open on the
// pointer log compares with the identity that its caller holds. It returns 0 when no
// head passes. cut is true when an UndoPointerLog of that database stopped before it
// renamed each file, so an Open finds only a part of the files.
func RootIdentity(fs xfs.FS) (id uint64, cut bool, err error) {
	return upgrade.RootIdentity(fs)
}

// UndoneSuffixes returns the suffix of each set of files that an UndoPointerLog moved
// aside in fs, in its root or in a channel directory, in rising order. It returns no
// suffix for a root that holds none of them.
func UndoneSuffixes(fs xfs.FS) ([]string, error) {
	return upgrade.UndoneSuffixes(fs)
}

// ClearDeletes clears each delete that has not finished in the database in fs, so the
// next Open drops none of their channels. No DB may be open on fs.
func ClearDeletes(fs xfs.FS) (err error) {
	return upgrade.ClearDeletes(fs)
}

// HoldsChannels reports whether the database in fs has the directory of a channel, also
// an empty one. No DB may be open on fs.
func HoldsChannels(fs xfs.FS) (bool, error) {
	return upgrade.HoldsChannels(fs)
}

// UndoOption is an option of RestoreMeta and RemoveConversion.
type UndoOption = upgrade.UndoOption

// WithUndoProgress sets the function that receives the progress of an undo. Each pass
// over the channel directories calls it after each one, with the count of directories
// done and their total. A RestoreMeta can make two passes.
func WithUndoProgress(progress func(done, total int)) UndoOption {
	return upgrade.WithUndoProgress(progress)
}

// OrphansDir is the name of a directory in the root that holds channels which a caller
// of RestoreMeta set aside.
const OrphansDir = upgrade.OrphansDir
