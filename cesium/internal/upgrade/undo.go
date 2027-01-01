// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package upgrade

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/recovery"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
)

// layoutFile reports whether name has the form that the pointer log layout gives each
// file but names.Channel: 16 hex digits and one extension, which the suffix of a
// segment file that a repair set aside can follow. Each kind of file that a later
// version adds must keep this form, because the undo of an older version sets a file
// aside by its form and not by its extension.
func layoutFile(name string) bool {
	name = recovery.AsideStem(name)
	ext := path.Ext(name)
	_, ok := names.ParseNumber(name, ext)
	return ok && ext != ""
}

// MetaFiles returns the paths of the metadata files of the channels in fs, as
// cesium.MetaFiles does.
func MetaFiles(fs xfs.FS) ([]string, error) {
	keys, err := names.ListDirs(fs)
	if err != nil {
		return nil, err
	}
	files := make([]string, 0, len(keys))
	for _, key := range keys {
		file := path.Join(names.Dir(key), meta.File)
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

// HoldsPointerLog reports whether fs holds a database of the pointer log, as
// cesium.HoldsPointerLog does.
func HoldsPointerLog(fs xfs.FS) (bool, error) {
	r, _, err := recovery.Open(&recovery.RootConfig{FS: fs})
	if err != nil {
		return false, err
	}
	if len(r.Heads) > 0 {
		return true, nil
	}
	name, err := r.DataFile()
	return name != "", err
}

// OrphansDir is the name of a directory in the root that holds channels which a caller
// of RestoreMeta set aside. A dash and a number can follow it. Open skips these
// directories.
const OrphansDir = "orphaned"

// RestoreMeta undoes the pointer log layout in fs, puts the metadata files in backup
// back, and moves each channel that backup does not know into the directory orphans, as
// cesium.RestoreMeta does.
func RestoreMeta(
	fs, backup xfs.FS,
	orphans string,
	opts ...UndoOption,
) (err error) {
	progress := undoProgress(opts)
	if _, err = UndoPointerLog(fs, progress); err != nil {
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
	if err = finishIntents(
		fs,
		lo.Reject(in.keys.Slice(), func(key channel.Key, _ int) bool {
			return kept.Contains(key)
		}),
	); err != nil {
		return err
	}
	live, err := names.ListDirs(fs)
	if err != nil {
		return err
	}
	backedUp, err := names.ListDirs(backup)
	if err != nil {
		return err
	}
	known := set.New(backedUp...)
	unknown := lo.Reject(live, func(key channel.Key, _ int) bool {
		return known.Contains(key)
	})
	if err = setAside(fs, unknown, orphans); err != nil {
		return err
	}
	for i, key := range backedUp {
		if err = copyMeta(backup, fs, names.Dir(key)); err != nil {
			return err
		}
		progress(i+1, len(backedUp))
	}
	if err = fs.SyncDir(""); err != nil {
		return err
	}
	return in.reset()
}

// setAside moves the directory of each channel in keys into the directory orphans.
func setAside(fs xfs.FS, keys []channel.Key, orphans string) error {
	if len(keys) == 0 {
		return nil
	}
	if _, err := fs.Sub(orphans); err != nil {
		return err
	}
	// A power loss can drop a directory whose entry is not durable, and with it each
	// channel moved into it.
	if err := fs.SyncDir(""); err != nil {
		return err
	}
	for _, key := range keys {
		dir := names.Dir(key)
		if err := xfs.Replace(fs, dir, path.Join(orphans, dir)); err != nil {
			return err
		}
	}
	return nil
}

// UndoPointerLog renames each file of the pointer log layout in fs and returns the
// suffix that it gave them, as cesium.UndoPointerLog does. It calls progress as
// WithUndoProgress says.
func UndoPointerLog(fs xfs.FS, progress func(done, total int)) (string, error) {
	u, err := undoOf(fs)
	if err != nil {
		return "", err
	}
	suffix := undoneSuffixOf(u.id)
	if err = u.each(fs, func(name string) error {
		return xfs.Replace(fs, name, name+suffix)
	}, progress); err != nil {
		return "", err
	}
	return suffix, nil
}

// RemoveConversion removes the files of the conversion that drew the identity id, or
// that stored none when id is 0, and reports whether it did, as
// cesium.RemoveConversion does.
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
	err = u.each(fs, func(name string) error {
		return xfs.Remove(fs, name)
	}, undoProgress(opts))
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

// RootIdentity returns the identity of the database in fs, or 0 when no head passes,
// and whether an undo of it was cut short, as cesium.RootIdentity does.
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
	keys []channel.Key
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
	if _, head := names.ParseNumber(u.source[0], ".head"); !head {
		return 0
	}
	return u.db
}

// unwritten reports whether the files of u in fs are only channel files, and log 1 with
// no frame.
func (u undo) unwritten(fs xfs.FS) (bool, error) {
	for _, name := range lo.Flatten(u.dirs) {
		if path.Base(name) != names.Channel {
			return false, nil
		}
	}
	for _, name := range slices.Concat(u.root, u.source) {
		g, ok := names.ParseNumber(name, ".log")
		if !ok || g != 1 {
			return false, nil
		}
		if empty, err := recovery.LogEmpty(fs, g); err != nil || !empty {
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
	all := func(dir string, files []string) error {
		for _, name := range files {
			if err := act(name); err != nil {
				return err
			}
		}
		if len(files) == 0 {
			return nil
		}
		return fs.SyncDir(dir)
	}
	for i, key := range u.keys {
		if err := all(names.Dir(key), u.dirs[i]); err != nil {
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
	r, _, err := recovery.Open(&recovery.RootConfig{FS: fs})
	if err != nil {
		return undo{}, err
	}
	db, source, err := r.Identity()
	if err != nil {
		return undo{}, err
	}
	u := undo{db: db}
	if u.keys, err = names.ListDirs(fs); err != nil {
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
		dir := names.Dir(key)
		infos, err := fs.List(dir)
		if err != nil {
			return undo{}, err
		}
		undoneIDs(ids, dir, infos)
		for _, info := range infos {
			name := info.Name()
			if !info.IsDir() && (name == names.Channel || layoutFile(name)) {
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

// UndoneSuffixes returns the suffix of each undone set of files in fs, in rising order,
// as cesium.UndoneSuffixes does.
func UndoneSuffixes(fs xfs.FS) ([]string, error) {
	infos, err := fs.List("")
	if err != nil {
		return nil, err
	}
	ids := make(map[string][]uint64)
	undoneIDs(ids, "", infos)
	keys, err := names.ListDirs(fs)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		dir := names.Dir(key)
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
	return lo.Map(
		slices.Sorted(maps.Keys(found)),
		func(id uint64, _ int) string { return undoneSuffixOf(id) },
	), nil
}

// undoneSuffixOf returns the suffix that an undo gives the files of the database whose
// identity is id.
func undoneSuffixOf(id uint64) string {
	return fmt.Sprintf(".%016x%s", id, names.UndoneSuffix)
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
		rest, ok := strings.CutSuffix(info.Name(), names.UndoneSuffix)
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
	var files []string
	for name, named := range ids {
		if slices.Contains(named, id) {
			files = append(files, name)
		}
	}
	if len(files) == 0 {
		return id
	}
	up := freeID(id+1, live, ids)
	renamedPast := func(other uint64) bool { return other > id && other <= up }
	for _, name := range files {
		if live.Contains(name) || slices.ContainsFunc(ids[name], renamedPast) {
			return up
		}
	}
	return id
}

// ClearDeletes clears each delete in fs that has not finished, as
// cesium.ClearDeletes does.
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
func keptIndexes(fs xfs.FS, in *intents) (set.Set[channel.Key], error) {
	keys, err := names.ListDirs(fs)
	if err != nil {
		return nil, err
	}
	codec := recovery.NewMetaCodec()
	kept := set.New[channel.Key]()
	for _, key := range keys {
		if in.keys.Contains(key) {
			continue
		}
		dir, err := fs.Sub(names.Dir(key))
		if err != nil {
			return nil, err
		}
		idx, err := namedIndex(dir, codec)
		if err != nil {
			return nil, err
		}
		if idx != 0 && in.keys.Contains(idx) {
			kept.Add(idx)
		}
	}
	return kept, nil
}

// namedIndex returns the index that the metadata file in dir names, or zero when the
// file is missing, does not decode, or names no index. It reads the file as stored, so
// it finds the index of a channel whose metadata does not validate.
func namedIndex(dir xfs.FS, codec encoding.Codec) (channel.Key, error) {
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

// removeChannelDir removes the data files of the channel directory name in fs, then its
// metadata, then the directory, so that a directory with no metadata holds no data. It
// keeps the files of an undone pointer log layout, and then syncs the directory in
// place of removing it.
func removeChannelDir(fs xfs.FS, name string) error {
	entries, err := fs.List(name)
	if err != nil {
		return err
	}
	undone := false
	for _, e := range entries {
		if names.IsUndone(e.Name()) {
			undone = true
			continue
		}
		if e.Name() == meta.File {
			continue
		}
		if err = xfs.Remove(fs, path.Join(name, e.Name())); err != nil {
			return err
		}
	}
	if err = xfs.Remove(fs, path.Join(name, meta.File)); err != nil {
		return err
	}
	if undone {
		return fs.SyncDir(name)
	}
	return xfs.Remove(fs, name)
}

// finishIntents removes the directory of each key in keys that fs holds, then syncs the
// root of fs.
func finishIntents(fs xfs.FS, keys []channel.Key) error {
	for _, key := range keys {
		dir := names.Dir(key)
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

// HoldsChannels reports whether fs has the directory of a channel, as
// cesium.HoldsChannels does.
func HoldsChannels(fs xfs.FS) (bool, error) {
	keys, err := names.ListDirs(fs)
	return len(keys) > 0, err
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
