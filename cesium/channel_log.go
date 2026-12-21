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
	"encoding/binary"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/convert"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// channelFile is the name of the file in each channel directory of the pointer log
// layout that holds the channel: a body length, a checksum of the length and the body,
// and the encoded channel.
const channelFile = "channel"

// channelHeaderSize is the size of the length and the checksum before the body.
const channelHeaderSize = 8

// writeChannelFile writes the channel file of ch in database db with codec to fs, the
// directory of ch, and syncs the file and the directory.
func writeChannelFile(fs xfs.FS, codec encoding.Encoder, db uint64, ch Channel) error {
	body, err := codec.Encode(ch)
	if err != nil {
		return err
	}
	b := make([]byte, channelHeaderSize, channelHeaderSize+len(body))
	binary.LittleEndian.PutUint32(b, uint32(len(body)))
	b = append(b, body...)
	binary.LittleEndian.PutUint32(b[4:], channelSum(db, ch.Key, b))
	f, err := fs.Open(channelFile, os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	if err != nil {
		return err
	}
	if _, err = f.WriteAt(b, 0); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return fs.SyncDir("")
}

// channelSum returns the checksum of the channel file b of key, over its length and its
// body.
func channelSum(db uint64, key ChannelKey, b []byte) uint32 {
	crc := place.Update(place.Channel(db, key).Start(), b[:4])
	return place.Update(crc, b[channelHeaderSize:])
}

// loadChannels reads the channel list of the pointer log layout from the channel file
// of each channel directory. A key with a live delete intent in snapshot loads as
// deleting. A channel file that fails its check twice, or no channel file, is a create
// or a removal that a stop cut short when the key holds no segment. loadChannels
// removes such a directory when it holds nothing but segment, check, and undone files,
// keeps the undone files, and loads the key as torn otherwise. A failed removal goes to
// the error handler, and the key loads as torn. A failed sync of the removals goes to
// the error handler, and the next Open removes a directory whose removal did not last.
// A key with no channel file whose newest segment holds its own stamps, and that no
// channel names as its index, is a clock that has no channel, and loads as no channel.
// On any other key with segments, and on a directory with no channel file that the
// conversion skipped, one with old data files and no meta.json or with the meta.json of
// the old layout, loadChannels skips the directory, keeps its files, and sends an error
// that wraps ErrMetaInvalid to the error handler. The directory of a virtual channel or
// of a channel that the old layout ignores loads as torn, with no error.
func (db *DB) loadChannels(snapshot *state.Snapshot) error {
	infos, err := db.fs.List("")
	if err != nil {
		return err
	}
	db.mu.channels = make(map[ChannelKey]logChannel)
	db.mu.torn = set.New[ChannelKey]()
	db.mu.deleting = set.New(snapshot.Intents...)
	removed := false
	clocks := set.New[ChannelKey]()
	for _, info := range infos {
		key, err := dirNameToKey(info.Name())
		if err != nil || !info.IsDir() || db.mu.deleting.Contains(key) {
			continue
		}
		ch, ok, err := db.readChannel(key)
		switch {
		case err != nil:
			return err
		case ok:
			db.mu.channels[ch.Key] = db.newLogChannel(ch)
		case db.engine.stored.Contains(key):
			clock, err := db.clockDir(key)
			if err != nil {
				return err
			}
			if clock {
				clocks.Add(key)
			} else {
				db.skipChannel(key)
			}
		default:
			skips, err := db.oldDirSkips(key)
			if err != nil {
				return err
			}
			if skips {
				db.mu.skippedDirs.Add(key)
				db.errorHandler(channel.Wrap(key, errors.Wrap(
					ErrMetaInvalid,
					"skipped a channel directory of the old layout that holds no channel",
				)))
				continue
			}
			cut, err := db.removeCutShort(key)
			if err != nil {
				return err
			}
			if !cut {
				db.mu.torn.Add(key)
			}
			removed = removed || cut
		}
	}
	for _, ch := range db.mu.channels {
		if clocks.Contains(ch.Index) {
			clocks.Remove(ch.Index)
			db.skipChannel(ch.Index)
		}
	}
	if removed {
		if err = db.fs.SyncDir(""); err != nil {
			db.errorHandler(errors.Mark(errors.Wrap(
				err,
				"failed to sync the removal of cut-short channel directories",
			), ErrRemoveFailed))
		}
	}
	return nil
}

// oldDirSkips reports whether the directory of key, which holds no channel file, is one
// of the old layout to skip. That is one with a meta.json that the conversion skipped
// as the old layout's Open does: one that is invalid or unread, or of a channel whose
// index the conversion skipped. It is also one with old data files and no meta.json, on
// which the old layout's Open fails. It reports false for a virtual channel and for one
// that the old layout ignores.
func (db *DB) oldDirSkips(key ChannelKey) (bool, error) {
	dir := keyToDirName(key)
	exists, err := db.fs.Exists(path.Join(dir, meta.File))
	if err != nil {
		return false, err
	}
	if !exists {
		return db.holdsOldFile(dir)
	}
	return convert.Skips(convert.Config{FS: db.fs, Codec: db.metaCodec}, key)
}

// holdsOldFile reports whether dir holds a data file of the old layout.
func (db *DB) holdsOldFile(dir string) (bool, error) {
	infos, err := db.fs.List(dir)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(infos, func(info os.FileInfo) bool {
		return !info.IsDir() && strings.HasSuffix(info.Name(), ".domain")
	}), nil
}

// skipChannel skips the directory of key, whose channel it cannot load, and reports it.
func (db *DB) skipChannel(key ChannelKey) {
	db.mu.skippedDirs.Add(key)
	db.errorHandler(channel.Wrap(key, errors.Wrap(
		ErrMetaInvalid,
		"skipped a channel whose channel file is missing or fails its check",
	)))
}

// clockDir reports whether the directory of key holds no channel file and the newest
// segment of key holds its own stamps.
func (db *DB) clockDir(key ChannelKey) (bool, error) {
	exists, err := db.fs.Exists(path.Join(keyToDirName(key), channelFile))
	return err == nil && !exists && db.engine.isClock(key), err
}

// removeCutShort removes the directory of key as removeLogDir does, when key has no
// channel file and no segment or intent in the state, and the directory holds nothing
// but segment, check, and undone files. It reports whether it did. A failed removal
// goes to the error handler, and so does a failed sync after the files went, which
// counts as done.
func (db *DB) removeCutShort(key ChannelKey) (bool, error) {
	dir := keyToDirName(key)
	infos, err := db.fs.List(dir)
	if err != nil {
		return false, err
	}
	for _, info := range infos {
		if info.IsDir() || !segmentFile(info.Name()) && !undoneFile(info.Name()) {
			return false, nil
		}
	}
	if _, err = removeLogDir(db.fs, dir); err != nil {
		db.errorHandler(removeFailedError(key, err))
		return errors.Is(err, errUnsynced), nil
	}
	return true, nil
}

// readChannel reads the channel file of key, and reads it once more when it fails its
// check. It returns false when the file fails both reads. A missing file is a channel
// directory with no channel, and readChannel skips it.
func (db *DB) readChannel(key ChannelKey) (Channel, bool, error) {
	return readChannel(db.fs, db.metaCodec, db.engine.db, key)
}

// readChannel reads the channel file of key in the root fs of database id with codec,
// as DB.readChannel does.
func readChannel(
	fs xfs.FS,
	codec encoding.Codec,
	id uint64,
	key ChannelKey,
) (Channel, bool, error) {
	name := path.Join(keyToDirName(key), channelFile)
	exists, err := fs.Exists(name)
	if err != nil || !exists {
		return Channel{}, false, err
	}
	for range 2 {
		b, err := readFile(fs, name)
		if err != nil {
			return Channel{}, false, err
		}
		if !channelPasses(id, key, b) {
			continue
		}
		var ch Channel
		if err = codec.Decode(b[channelHeaderSize:], &ch); err != nil {
			return Channel{}, false, errors.Wrapf(
				place.ErrCorrupt,
				"the channel file of key %d passes its check but does not decode: %v",
				key,
				err,
			)
		}
		return ch, true, nil
	}
	return Channel{}, false, nil
}

// channelPasses reports whether b is a whole channel file of key that passes its check.
func channelPasses(db uint64, key ChannelKey, b []byte) bool {
	if len(b) < channelHeaderSize {
		return false
	}
	n := binary.LittleEndian.Uint32(b)
	if uint64(len(b)) != channelHeaderSize+uint64(n) {
		return false
	}
	return binary.LittleEndian.Uint32(b[4:]) == channelSum(db, key, b)
}

func readFile(fs xfs.FS, name string) (b []byte, err error) {
	f, err := fs.Open(name, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	b = make([]byte, info.Size())
	if _, err = f.ReadAt(b, 0); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return b, nil
}

// storedSize returns the size of the samples that readers see in ch, which may be nil.
func storedSize(ch *state.Channel) telem.Size {
	if ch == nil {
		return 0
	}
	return ch.Size()
}
