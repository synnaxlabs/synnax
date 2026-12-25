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
	"github.com/synnaxlabs/x/encoding"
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
// file but channelFile: 16 hex digits and one extension, which the suffix of a segment
// file that a repair set aside can follow. Each kind of file that a later version adds
// must keep this form, because the undo of an older version sets a file aside by its
// form and not by its extension.
func layoutFile(name string) bool {
	name = asideStem(name)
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

// HoldsPointerLog reports whether fs holds a database of the pointer log: a head, also
// an incomplete one, or a part or a segment file whose heads and logs are lost. Any
// other root is on the old layout: a backup of a root on the pointer log holds no file
// of fs, and its restore leaves fs as it is. No DB may be open on fs.
func HoldsPointerLog(fs xfs.FS) (bool, error) {
	r := &recovery{fs: fs}
	if _, err := r.list(); err != nil {
		return false, err
	}
	if len(r.heads) > 0 {
		return true, nil
	}
	name, err := r.dataFile()
	return name != "", err
}

// OrphansDir is the name of a directory in the root that holds channels which a caller
// of RestoreMeta set aside. A dash and a number can follow it. Open skips these
// directories.
const OrphansDir = "orphaned"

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
	progress := undoProgress(opts)
	if _, err = undoPointerLog(fs, progress); err != nil {
		return err
	}
	in, err := openIntents(fs)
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
	for i, key := range backedUp {
		if err = copyMeta(backup, fs, keyToDirName(key)); err != nil {
			return err
		}
		progress(i+1, len(backedUp))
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
// that no file takes. It returns the suffix that it gave the files. It renames the
// files of the channel directories, then those of the root, then the file it read the
// identity from, and syncs each directory after its renames. So an undo that a crash
// cuts short reads the same identity again from that file, and takes the same suffix
// again. No DB may be open on fs.
func UndoPointerLog(fs xfs.FS) (string, error) {
	return undoPointerLog(fs, undoProgress(nil))
}

func undoPointerLog(fs xfs.FS, progress func(done, total int)) (string, error) {
	u, err := undoOf(fs)
	if err != nil {
		return "", err
	}
	suffix := undoneSuffixOf(u.id)
	if err = u.each(fs, func(name string) error {
		return fs.Rename(name, name+suffix)
	}, progress); err != nil {
		return "", err
	}
	return suffix, nil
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
	u, err := undoOf(fs)
	if err != nil || u.begun || u.empty() {
		return false, err
	}
	if head := u.headDB(); id == 0 || (head != 0 && head != id) {
		if unwritten, err := u.unwritten(fs); err != nil || !unwritten {
			return false, err
		}
	}
	err = u.each(fs, fs.Remove, undoProgress(opts))
	return err == nil, err
}

// UndoOption is an option of RestoreMeta and RemoveConversion.
type UndoOption func(*undoOptions)

type undoOptions struct{ progress func(done, total int) }

// WithUndoProgress sets the function that receives the progress of an undo. Each pass
// over the channel directories calls it after each one, with the count of directories
// done and their total. A RestoreMeta can make two passes.
func WithUndoProgress(progress func(done, total int)) UndoOption {
	return func(o *undoOptions) { o.progress = progress }
}

// undoProgress returns the function of the last WithUndoProgress in opts, or one that
// does nothing.
func undoProgress(opts []UndoOption) func(done, total int) {
	o := undoOptions{progress: func(int, int) {}}
	for _, opt := range opts {
		opt(&o)
	}
	return o.progress
}

// RootIdentity returns the identity of the database whose files the root of fs holds:
// the one that the newest head that passes its checks names, which an Open on the
// pointer log compares with the identity that its caller holds. It returns 0 when no
// head passes. cut is true when an UndoPointerLog of that database stopped before it
// renamed each file, so an Open finds only a part of the files.
func RootIdentity(fs xfs.FS) (id uint64, cut bool, err error) {
	u, err := undoOf(fs)
	if err != nil {
		return 0, false, err
	}
	id = u.headDB()
	return id, id != 0 && u.begun, nil
}

// undo is what an UndoPointerLog renames, or a RemoveConversion removes.
type undo struct {
	// db is the identity of the database, and id the identity in the suffix.
	db, id uint64
	// begun is true when files with that suffix exist, which an undo that stopped
	// before its end renamed.
	begun bool
	// keys are the channel directories, and dirs the files to rename in each.
	keys []ChannelKey
	dirs [][]string
	// root holds the logs, parts, and heads without source, which holds the file that
	// names db, or nothing when no file does.
	root, source []string
}

// empty reports whether u holds no file.
func (u undo) empty() bool {
	return len(u.root)+len(u.source)+len(lo.Flatten(u.dirs)) == 0
}

// headDB returns the identity that the newest head that passes its checks names, or 0
// when none passes.
func (u undo) headDB() uint64 {
	if len(u.source) == 0 {
		return 0
	}
	if _, head := numberOf(u.source[0], ".head"); !head {
		return 0
	}
	return u.db
}

// unwritten reports whether the files of u in fs are only channel files, and log 1 with
// no frame.
func (u undo) unwritten(fs xfs.FS) (bool, error) {
	for _, name := range lo.Flatten(u.dirs) {
		if path.Base(name) != channelFile {
			return false, nil
		}
	}
	r := &recovery{fs: fs}
	for _, name := range slices.Concat(u.root, u.source) {
		g, ok := numberOf(name, ".log")
		if !ok || g != 1 {
			return false, nil
		}
		if empty, err := r.logEmpty(g); err != nil || !empty {
			return false, err
		}
	}
	return true, nil
}

// each calls act with the name of each file of u in fs: the files of the channel
// directories, then root, then source. It syncs each directory after its files, and
// calls progress after each channel directory.
func (u undo) each(
	fs xfs.FS,
	act func(name string) error,
	progress func(done, total int),
) error {
	all := func(dir string, names []string) error {
		for _, name := range names {
			if err := act(name); err != nil {
				return err
			}
		}
		if len(names) == 0 {
			return nil
		}
		return fs.SyncDir(dir)
	}
	for i, key := range u.keys {
		if err := all(keyToDirName(key), u.dirs[i]); err != nil {
			return err
		}
		progress(i+1, len(u.keys))
	}
	if err := all("", u.root); err != nil {
		return err
	}
	return all("", u.source)
}

// undoOf returns what an UndoPointerLog of fs renames.
func undoOf(fs xfs.FS) (undo, error) {
	r := &recovery{fs: fs}
	if _, err := r.list(); err != nil {
		return undo{}, err
	}
	db, source, err := r.identity()
	if err != nil {
		return undo{}, err
	}
	u := undo{db: db}
	if u.keys, err = channelKeys(fs); err != nil {
		return undo{}, err
	}
	infos, err := fs.List("")
	if err != nil {
		return undo{}, err
	}
	ids := make(map[string][]uint64)
	undoneIDs(ids, "", infos)
	u.dirs = make([][]string, len(u.keys))
	for i, key := range u.keys {
		dir := keyToDirName(key)
		infos, err := fs.List(dir)
		if err != nil {
			return undo{}, err
		}
		undoneIDs(ids, dir, infos)
		for _, info := range infos {
			name := info.Name()
			if !info.IsDir() && (name == channelFile || layoutFile(name)) {
				u.dirs[i] = append(u.dirs[i], path.Join(dir, name))
			}
		}
	}
	u.root = rootFiles(infos, source)
	if source != "" {
		u.source = []string{source}
	}
	live := set.New(slices.Concat(lo.Flatten(u.dirs), u.root, u.source)...)
	u.id = freeID(db, live, ids)
	for _, named := range ids {
		u.begun = u.begun || slices.Contains(named, u.id)
	}
	return u, nil
}

// UndoneSuffixes returns the suffix of each set of files that an UndoPointerLog moved
// aside in fs, in its root or in a channel directory, in rising order. It returns no
// suffix for a root that holds none of them.
func UndoneSuffixes(fs xfs.FS) ([]string, error) {
	infos, err := fs.List("")
	if err != nil {
		return nil, err
	}
	ids := make(map[string][]uint64)
	undoneIDs(ids, "", infos)
	keys, err := channelKeys(fs)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		dir := keyToDirName(key)
		infos, err := fs.List(dir)
		if err != nil {
			return nil, err
		}
		undoneIDs(ids, dir, infos)
	}
	found := set.New[uint64]()
	for _, named := range ids {
		found.Add(named...)
	}
	sorted := found.Slice()
	slices.Sort(sorted)
	return lo.Map(
		sorted,
		func(id uint64, _ int) string { return undoneSuffixOf(id) },
	), nil
}

// undoneSuffixOf returns the suffix that an undo gives the files of the database whose
// identity is id.
func undoneSuffixOf(id uint64) string {
	return fmt.Sprintf(".%016x%s", id, undoneSuffix)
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

// ClearDeletes clears each delete that has not finished in the database in fs, so the
// next Open drops none of their channels. No DB may be open on fs.
func ClearDeletes(fs xfs.FS) (err error) {
	exists, err := fs.Exists(intentsFile)
	if err != nil || !exists {
		return err
	}
	in, err := openIntents(fs)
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

// namedIndex returns the index that the metadata file in dir names, or zero when the
// file is missing, does not decode, or names no index. It reads the file as stored, so
// it finds the index of a channel whose metadata does not validate.
func namedIndex(dir xfs.FS, codec encoding.Codec) (ChannelKey, error) {
	exists, err := dir.Exists(meta.File)
	if err != nil || !exists {
		return 0, err
	}
	ch, err := meta.Read(dir, codec)
	if errors.Is(err, meta.ErrInvalid) {
		return 0, nil
	}
	if err != nil || ch.IsIndex {
		return 0, err
	}
	return ch.Index, nil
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
