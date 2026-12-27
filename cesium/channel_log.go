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
	"os"
	"path"
	"slices"
	"strings"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/convert"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

// loadChannels reads the channel directories of the root. A directory of a key with
// segments or part records loads with them, and a leftover channel file in it is
// ignored. A directory with no segment that the conversion skipped, one with old data
// files and no meta.json or with the meta.json of the old layout, is skipped: its files
// stay, and an error that wraps ErrMetaInvalid goes to the error handler. A directory
// that holds nothing but segment, check, undone, and channel files, or that holds
// names.Dropped, is cut short and removed. Any other directory, such as that of a
// virtual channel or of a channel that the old layout ignores, loads as torn, with no
// error.
func loadChannels(e *engine, codec encoding.Codec, snapshot *state.Snapshot) error {
	keys, err := names.ListDirs(e.fs)
	if err != nil {
		return err
	}
	e.keys.deleting.Add(snapshot.Intents...)
	removed := false
	for _, key := range keys {
		if e.keys.deleting.Contains(key) || e.stored.Contains(key) {
			continue
		}
		dropped, err := e.fs.Exists(path.Join(names.Dir(key), names.Dropped))
		if err != nil {
			return err
		}
		skips := false
		if !dropped {
			if skips, err = oldDirSkips(e, codec, key); err != nil {
				return err
			}
		}
		if skips {
			e.keys.skipped.Add(key)
			e.errorHandler(channel.Wrap(key, errors.Wrap(
				ErrMetaInvalid,
				"skipped a channel directory of the old layout that holds no channel",
			)))
			continue
		}
		cut, err := removeCutShort(e, key, dropped)
		if err != nil {
			return err
		}
		if !cut {
			e.keys.torn.Add(key)
		}
		removed = removed || cut
	}
	if removed {
		if err = e.fs.SyncDir(""); err != nil {
			e.errorHandler(errors.Mark(errors.Wrap(
				err,
				"failed to sync the removal of cut-short channel directories",
			), ErrCleanFailed))
		}
	}
	return nil
}

// oldDirSkips reports whether the directory of key, which the state does not store, is
// one of the old layout to skip. That is one with a meta.json that the conversion
// skipped as the old layout's Open does: one that is invalid or unread, or of a channel
// whose index the conversion skipped. It is also one with old data files and no
// meta.json, on which the old layout's Open fails. It reports false for a virtual
// channel and for one that the old layout ignores.
func oldDirSkips(e *engine, codec encoding.Codec, key ChannelKey) (bool, error) {
	dir := names.Dir(key)
	exists, err := e.fs.Exists(path.Join(dir, meta.File))
	if err != nil {
		return false, err
	}
	if !exists {
		return holdsOldFile(e, dir)
	}
	return convert.Skips(convert.Config{FS: e.fs, Codec: codec}, key)
}

// holdsOldFile reports whether dir holds a data file of the old layout.
func holdsOldFile(e *engine, dir string) (bool, error) {
	infos, err := e.fs.List(dir)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(infos, func(info os.FileInfo) bool {
		return !info.IsDir() && strings.HasSuffix(info.Name(), ".domain")
	}), nil
}

// cutShortFile reports whether info is a segment, check, undone, or channel file.
func cutShortFile(info xfs.FileInfo) bool {
	name := info.Name()
	return !info.IsDir() &&
		(names.IsSegmentOrCheck(name) || names.IsUndone(name) || name == names.Channel)
}

// removeCutShort removes the directory of key as removeLogDir does, when key has no
// segment or intent in the state, and the directory holds nothing but segment, check,
// undone, and leftover channel files, or dropped is true for its names.Dropped. Such a
// directory holds no data: it is that of a delete that a crash cut short, or of a
// channel whose every sample a failed sync took back. It reports whether it did. A
// failed removal goes to the error handler as ErrCleanFailed, and so does a failed sync
// after the files went, which counts as done.
func removeCutShort(e *engine, key ChannelKey, dropped bool) (bool, error) {
	dir := names.Dir(key)
	if !dropped {
		infos, err := e.fs.List(dir)
		if err != nil {
			return false, err
		}
		for _, info := range infos {
			if !cutShortFile(info) {
				return false, nil
			}
		}
	}
	if _, err := removeLogDir(e.fs, dir); err != nil {
		e.errorHandler(channel.Wrap(key, errors.Mark(errors.Wrap(
			err,
			"failed to remove a cut-short channel directory, which holds no data",
		), ErrCleanFailed)))
		return errors.Is(err, errUnsynced), nil
	}
	return true, nil
}

// storedSize returns the size of the samples that readers see in ch, which may be nil.
func storedSize(ch *state.Channel) telem.Size {
	if ch == nil {
		return 0
	}
	return ch.Size()
}
