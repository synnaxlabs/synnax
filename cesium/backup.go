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
	"fmt"
	"path"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
)

// undoneSuffix ends the name that an undo gives each file of the pointer log layout.
const undoneSuffix = ".undone"

// MetaFiles returns the paths in fs of the metadata files of every channel of the
// database in fs. A copy of these files is a backup of the database without telemetry.
// No DB may be open on fs.
func MetaFiles(fs xfs.FS) ([]string, error) {
	keys, err := channelKeys(fs)
	if err != nil {
		return nil, err
	}
	files := make([]string, 0, len(keys))
	for _, key := range keys {
		file := path.Join(keyToDirName(key), meta.File)
		exists, err := fs.Exists(file)
		if err != nil {
			return nil, err
		}
		if exists {
			files = append(files, file)
		}
	}
	return files, nil
}

// RestoreMeta puts the metadata files in backup, at the paths that MetaFiles returns,
// back into the database in fs, and keeps the telemetry. It first renames each file of
// the pointer log layout in fs to <name>.<identity>.undone, with the identity of its
// database in hex, so the old layout opens fs again and a later restore keeps these
// files. It then removes the files of each channel whose delete has not finished, so a
// channel that backup knows comes back with no data. As Open does, it keeps the files
// of
// such a channel that a kept channel names as its index. It moves the directory of each
// channel that backup has no metadata for into the directory orphans in fs, which it
// creates when needed. It then clears the deletes. Its changes are durable when it
// returns, and a power loss before then loses no channel. No DB may be open on fs.
func RestoreMeta(fs, backup xfs.FS, orphans string) (err error) {
	if err = undoPointerLog(fs); err != nil {
		return err
	}
	in, _, err := openIntents(fs)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, in.Close()) }()
	kept, err := keptIndexes(fs, in)
	if err != nil {
		return err
	}
	if err = finishIntents(fs, lo.Reject(in.live(), func(key ChannelKey, _ int) bool {
		return kept.Contains(key)
	})); err != nil {
		return err
	}
	live, err := channelKeys(fs)
	if err != nil {
		return err
	}
	backedUp, err := channelKeys(backup)
	if err != nil {
		return err
	}
	known := set.New(backedUp...)
	unknown := lo.Reject(live, func(key ChannelKey, _ int) bool {
		return known.Contains(key)
	})
	if len(unknown) > 0 {
		if _, err = fs.Sub(orphans); err != nil {
			return err
		}
		// A power loss can drop a directory whose entry is not durable, and with it
		// each channel moved into it.
		if err = fs.SyncDir(""); err != nil {
			return err
		}
	}
	for _, key := range unknown {
		dir := keyToDirName(key)
		if err = fs.Rename(dir, path.Join(orphans, dir)); err != nil {
			return err
		}
	}
	for _, key := range backedUp {
		if err = copyMeta(backup, fs, keyToDirName(key)); err != nil {
			return err
		}
	}
	if err = fs.SyncDir(""); err != nil {
		return err
	}
	return in.reset()
}

// undoPointerLog renames each file of the pointer log layout in fs to
// <name>.<identity>.undone. It renames the files of the channel directories, then the
// logs, then the heads, and syncs each directory after its renames, so an undo that a
// crash cuts short reads the same identity again from a head that is left.
func undoPointerLog(fs xfs.FS) error {
	r := &recovery{fs: fs}
	if _, err := r.list(); err != nil {
		return err
	}
	db, err := r.identity()
	if err != nil {
		return err
	}
	suffix := fmt.Sprintf(".%016x%s", db, undoneSuffix)
	keys, err := channelKeys(fs)
	if err != nil {
		return err
	}
	for _, key := range keys {
		dir := keyToDirName(key)
		infos, err := fs.List(dir)
		if err != nil {
			return err
		}
		var names []string
		for _, info := range infos {
			name := info.Name()
			if !info.IsDir() && (name == channelFile || segmentFile(name)) {
				names = append(names, path.Join(dir, name))
			}
		}
		if err = renameAll(fs, dir, names, suffix); err != nil {
			return err
		}
	}
	logs := lo.Map(r.logs, func(g uint64, _ int) string { return log.Name(g) })
	if err = renameAll(fs, "", logs, suffix); err != nil {
		return err
	}
	heads := lo.Map(r.heads, func(g uint64, _ int) string { return checkpoint.Name(g) })
	return renameAll(fs, "", heads, suffix)
}

// identity returns the identity of the database whose heads and logs r lists: that of
// the newest head that passes its checks, else that of the newest log whose header
// passes, else 0.
func (r *recovery) identity() (uint64, error) {
	for _, g := range slices.Backward(r.heads) {
		h, _, err := checkpoint.Read(r.fs, g)
		if err == nil {
			return h.DB, nil
		}
		if !errors.Is(err, checkpoint.ErrIncomplete) &&
			!errors.Is(err, place.ErrCorrupt) {
			return 0, err
		}
	}
	b := make([]byte, log.FramesStart)
	for _, g := range slices.Backward(r.logs) {
		clear(b)
		if err := r.reread(g, b, 0); err != nil {
			return 0, err
		}
		if db, ok := log.HeaderDB(b); ok {
			if _, _, ok = r.header(b, db, g); ok {
				return db, nil
			}
		}
	}
	return 0, nil
}

// renameAll renames each of names, in directory dir of fs, to the name with suffix
// after it, then syncs dir when it renamed any.
func renameAll(fs xfs.FS, dir string, names []string, suffix string) error {
	for _, name := range names {
		if err := fs.Rename(name, name+suffix); err != nil {
			return err
		}
	}
	if len(names) == 0 {
		return nil
	}
	return fs.SyncDir(dir)
}

// ClearDeletes clears each delete that has not finished in the database in fs, so the
// next Open drops none of their channels. No DB may be open on fs.
func ClearDeletes(fs xfs.FS) (err error) {
	exists, err := fs.Exists(intentsFile)
	if err != nil || !exists {
		return err
	}
	in, _, err := openIntents(fs)
	if err != nil {
		return err
	}
	return errors.Join(in.reset(), in.Close())
}

// keptIndexes returns each key with a live intent in in that the metadata of a channel
// in fs with no live intent names as its index. Open keeps the files of such an index
// until those channels go, so a restore keeps them too.
func keptIndexes(fs xfs.FS, in *intents) (set.Set[ChannelKey], error) {
	keys, err := channelKeys(fs)
	if err != nil {
		return nil, err
	}
	codec := newMetaCodec()
	kept := set.New[ChannelKey]()
	for _, key := range keys {
		if in.has(key) {
			continue
		}
		dir, err := fs.Sub(keyToDirName(key))
		if err != nil {
			return nil, err
		}
		idx, err := namedIndex(context.Background(), dir, codec)
		if err != nil {
			return nil, err
		}
		if idx != 0 && in.has(idx) {
			kept.Add(idx)
		}
	}
	return kept, nil
}

// finishIntents removes the directory of each key in keys that fs holds, then syncs the
// root of fs.
func finishIntents(fs xfs.FS, keys []ChannelKey) error {
	for _, key := range keys {
		dir := keyToDirName(key)
		exists, err := fs.Exists(dir)
		if err != nil {
			return err
		}
		if exists {
			if err = removeChannelDir(fs, dir); err != nil {
				return err
			}
		}
	}
	return fs.SyncDir("")
}

// channelKeys returns the keys of the channel directories in fs. It skips the
// directories of deleted channels and every other entry.
func channelKeys(fs xfs.FS) ([]ChannelKey, error) {
	infos, err := fs.List("")
	if err != nil {
		return nil, err
	}
	var keys []ChannelKey
	for _, info := range infos {
		if key, err := dirNameToKey(info.Name()); info.IsDir() && err == nil {
			keys = append(keys, key)
		}
	}
	return keys, nil
}

// copyMeta copies the metadata file of the channel directory dir from src to dst, when
// src has one, and syncs dir in dst. It syncs dir also when the file was there before,
// since an earlier restore that failed can have left a copy that is not durable.
func copyMeta(src, dst xfs.FS, dir string) error {
	file := path.Join(dir, meta.File)
	if exists, err := src.Exists(file); err != nil || !exists {
		return err
	}
	if _, err := dst.Sub(dir); err != nil {
		return err
	}
	if err := xfs.CopyFile(src, dst, file); err != nil {
		return err
	}
	return dst.SyncDir(dir)
}
