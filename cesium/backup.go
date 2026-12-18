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
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
)

// undoneSuffix ends the name that an undo gives each file of the pointer log layout.
const undoneSuffix = ".undone"

// undoneFile reports whether name is the name that an undo gives a file of the pointer
// log layout.
func undoneFile(name string) bool { return strings.HasSuffix(name, undoneSuffix) }

// layoutFile reports whether name has the form that the pointer log layout gives each
// file but channelFile: 16 hex digits and one extension. Each kind of file that a later
// version adds must keep this form, because the undo of an older version sets a file
// aside by its form and not by its extension.
func layoutFile(name string) bool {
	ext := path.Ext(name)
	_, ok := numberOf(name, ext)
	return ok && ext != ""
}

// MetaFiles returns the paths in fs of the metadata files of every channel of the
// database in fs. A copy of these files is a backup of the old layout without
// telemetry. No DB may be open on fs.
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

// HoldsHead reports whether fs holds a head of the pointer log, also an incomplete one.
// A root with no head is on the old layout: a backup of a root with a head holds no
// file
// of fs, and its restore leaves fs as it is. No DB may be open on fs.
func HoldsHead(fs xfs.FS) (bool, error) {
	r := &recovery{fs: fs}
	if _, err := r.list(); err != nil {
		return false, err
	}
	return len(r.heads) > 0, nil
}

// OrphansDir is the name of a directory in the root that holds channels which a caller
// of RestoreMeta set aside. A dash and a number can follow it. Open skips these
// directories.
const OrphansDir = "orphaned"

func isOrphansDir(name string) bool {
	suffix, ok := strings.CutPrefix(name, OrphansDir)
	if !ok || suffix == "" {
		return ok
	}
	number, ok := strings.CutPrefix(suffix, "-")
	_, err := strconv.ParseUint(number, 10, 64)
	return ok && err == nil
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
func RestoreMeta(fs, backup xfs.FS, orphans string) (err error) {
	if _, err = UndoPointerLog(fs); err != nil {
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

// UndoPointerLog renames each file of the pointer log layout in fs, also of a kind that
// only a newer version knows, to <name>.<identity>.undone, so the old layout opens fs
// again and the next Open on the pointer log converts the old layout again. When files
// of an earlier undo take the identity of the database, it takes the next identity up
// that no file takes, and it returns the identity that it took. It renames the files of
// the channel directories, then those of the root, then the file it read the identity
// from, and syncs each directory after its renames. So an undo that a crash cuts short
// reads the same identity again from that file, and takes the same suffix again. No DB
// may be open on fs.
func UndoPointerLog(fs xfs.FS) (uint64, error) {
	r := &recovery{fs: fs}
	if _, err := r.list(); err != nil {
		return 0, err
	}
	db, source, err := r.identity()
	if err != nil {
		return 0, err
	}
	keys, err := channelKeys(fs)
	if err != nil {
		return 0, err
	}
	infos, err := fs.List("")
	if err != nil {
		return 0, err
	}
	ids := make(map[string][]uint64)
	undoneIDs(ids, "", infos)
	dirs := make([][]string, len(keys))
	for i, key := range keys {
		dir := keyToDirName(key)
		infos, err := fs.List(dir)
		if err != nil {
			return 0, err
		}
		undoneIDs(ids, dir, infos)
		for _, info := range infos {
			name := info.Name()
			if !info.IsDir() && (name == channelFile || layoutFile(name)) {
				dirs[i] = append(dirs[i], path.Join(dir, name))
			}
		}
	}
	root := rootFiles(infos, source)
	var last []string
	if source != "" {
		last = []string{source}
	}
	live := set.New(slices.Concat(lo.Flatten(dirs), root, last)...)
	id := freeID(db, live, ids)
	suffix := fmt.Sprintf(".%016x%s", id, undoneSuffix)
	for i, key := range keys {
		if err = renameAll(fs, keyToDirName(key), dirs[i], suffix); err != nil {
			return 0, err
		}
	}
	if err = renameAll(fs, "", root, suffix); err != nil {
		return 0, err
	}
	return id, renameAll(fs, "", last, suffix)
}

// rootFiles returns the names of the files of the pointer log layout in the root but
// source. infos lists the root.
func rootFiles(infos []xfs.FileInfo, source string) []string {
	var root []string
	for _, info := range infos {
		name := info.Name()
		if !info.IsDir() && layoutFile(name) && name != source {
			root = append(root, name)
		}
	}
	return root
}

// undoneIDs adds to ids the identity of each file of infos, in directory dir, that an
// undo renamed, under the name the file had before.
func undoneIDs(ids map[string][]uint64, dir string, infos []xfs.FileInfo) {
	for _, info := range infos {
		rest, ok := strings.CutSuffix(info.Name(), undoneSuffix)
		dot := len(rest) - 17
		if !ok || info.IsDir() || dot < 0 || rest[dot] != '.' {
			continue
		}
		id, err := strconv.ParseUint(rest[dot+1:], 16, 64)
		if err != nil {
			continue
		}
		name := path.Join(dir, rest[:dot])
		ids[name] = append(ids[name], id)
	}
}

// freeID returns the first id up from id that no file of ids takes. A file takes its id
// when the name it had before is in live, or when that name also has a higher id at or
// below the first free id above it. So an id that an undo renamed a name past stays
// taken, and the higher id of an unrelated earlier undo does not take it.
func freeID(id uint64, live set.Set[string], ids map[string][]uint64) uint64 {
	var names []string
	for name, named := range ids {
		if slices.Contains(named, id) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return id
	}
	up := freeID(id+1, live, ids)
	renamedPast := func(other uint64) bool { return other > id && other <= up }
	for _, name := range names {
		if live.Contains(name) || slices.ContainsFunc(ids[name], renamedPast) {
			return up
		}
	}
	return id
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
		idx, err := namedIndex(dir, codec)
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

// HoldsChannels reports whether the database in fs has the directory of a channel, also
// an empty one. No DB may be open on fs.
func HoldsChannels(fs xfs.FS) (bool, error) {
	keys, err := channelKeys(fs)
	return len(keys) > 0, err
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
