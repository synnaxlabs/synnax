// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package recovery

import (
	"encoding/binary"
	jsonv2 "encoding/json/v2"
	"io"
	"os"
	"path"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
)

// NewMetaCodec returns the default codec of channel metadata. It matches object names
// case-insensitively because databases written before Channel.Virtual and
// Channel.Concurrency carried json tags stored them under their Go field names.
func NewMetaCodec() encoding.Codec {
	return json.NewCodec(jsonv2.MatchCaseInsensitiveNames(true))
}

// channelHeaderSize is the size of the length and the checksum before the body.
const channelHeaderSize = 8

// WriteChannelFile writes the channel file of ch in database db with codec to fs, the
// directory of ch, and syncs the file and the directory. The file holds a body length,
// a checksum of the length and the body, and the encoded channel.
func WriteChannelFile(
	fs xfs.FS,
	codec encoding.Encoder,
	db uint64,
	ch channel.Channel,
) error {
	body, err := codec.Encode(ch)
	if err != nil {
		return err
	}
	b := make([]byte, channelHeaderSize, channelHeaderSize+len(body))
	binary.LittleEndian.PutUint32(b, uint32(len(body)))
	b = append(b, body...)
	binary.LittleEndian.PutUint32(b[4:], channelSum(db, ch.Key, b))
	f, err := fs.Open(names.Channel, os.O_CREATE|os.O_RDWR|os.O_TRUNC)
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

// readChannel reads the channel file of key in the root fs of database id with codec,
// and reads it once more when it fails its check. It returns false when the file is
// missing or fails both reads.
func readChannel(
	fs xfs.FS,
	codec encoding.Codec,
	id uint64,
	key channel.Key,
) (channel.Channel, bool, error) {
	name := path.Join(names.Dir(key), names.Channel)
	exists, err := fs.Exists(name)
	if err != nil || !exists {
		return channel.Channel{}, false, err
	}
	for range 2 {
		b, err := readFile(fs, name)
		if err != nil {
			return channel.Channel{}, false, err
		}
		if !channelPasses(id, key, b) {
			continue
		}
		var ch channel.Channel
		if err = codec.Decode(b[channelHeaderSize:], &ch); err != nil {
			return channel.Channel{}, false, errors.Wrapf(
				place.ErrCorrupt,
				"the channel file of key %d passes its check but does not decode: %v",
				key,
				err,
			)
		}
		return ch, true, nil
	}
	return channel.Channel{}, false, nil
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

// channelPasses reports whether b is a whole channel file of key that passes its check.
func channelPasses(db uint64, key channel.Key, b []byte) bool {
	if len(b) < channelHeaderSize {
		return false
	}
	n := binary.LittleEndian.Uint32(b)
	if uint64(len(b)) != channelHeaderSize+uint64(n) {
		return false
	}
	return binary.LittleEndian.Uint32(b[4:]) == channelSum(db, key, b)
}

// channelSum returns the checksum of the channel file b of key, over its length and its
// body.
func channelSum(db uint64, key channel.Key, b []byte) uint32 {
	crc := place.Update(place.Channel(db, key).Start(), b[:4])
	return place.Update(crc, b[channelHeaderSize:])
}
