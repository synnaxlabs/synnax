// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package meta reads and writes the metadata file that describes the channel in each
// channel directory.
package meta

import (
	"context"
	"os"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/migrate"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
)

// File is the name of the metadata file in the directory of a channel.
const File = "meta.json"

// ErrInvalid marks the error of a metadata file that does not decode or validate, or
// that names another channel.
var ErrInvalid = errors.New("invalid channel metadata")

// ErrIgnoreChannel lets callers know that this channel is no longer valid and should be
// ignored when opening a DB.
var ErrIgnoreChannel = errors.New("channel should be ignored")

// Open reads the metadata file for a database whose data is kept in fsys and is encoded
// by the provided encoder. If the file does not exist, it will be created and synced
// with its directory. If the file does exist, it will be read and migrated to the
// current version in memory, and keeps its stored version. The provided channel should
// have all fields required by the DB correctly set. The error wraps ErrInvalid when the
// file does not decode or validate, or names a channel other than ch.Key.
func Open(
	ctx context.Context,
	fsys fs.FS,
	ch channel.Channel,
	codec encoding.Codec,
) (channel.Channel, error) {
	exists, err := fsys.Exists(File)
	if err != nil {
		return channel.Channel{}, err
	}
	if exists {
		read, err := Read(ctx, fsys, codec)
		if err != nil {
			return channel.Channel{}, err
		}
		state := migrate.Migrate(migrate.DBState{Channel: read, FS: fsys})
		if state.ShouldIgnoreChannel {
			return channel.Channel{}, ErrIgnoreChannel
		}
		if err := state.Channel.Validate(); err != nil {
			return channel.Channel{}, errors.Mark(err, ErrInvalid)
		}
		if state.Channel.Key != ch.Key {
			return channel.Channel{}, errors.Mark(errors.Newf(
				"metadata names channel <%d> in the directory of channel <%d>",
				state.Channel.Key,
				ch.Key,
			), ErrInvalid)
		}
		return state.Channel, nil
	}
	if err := Write(fsys, ch, codec); err != nil {
		return channel.Channel{}, err
	}
	return ch, nil
}

// Write validates ch and writes it to the metadata file in fsys, in place of any file
// there, then syncs the file with its directory.
func Write(fsys fs.FS, ch channel.Channel, codec encoding.Codec) error {
	if err := ch.Validate(); err != nil {
		return err
	}
	data, err := codec.Encode(ch)
	if err != nil {
		return err
	}
	return fs.WriteFileSynced(fsys, File, data)
}

// Read reads the metadata file for a database whose data is kept in fs and is encoded
// by the provided encoder.
func Read(
	ctx context.Context,
	fs fs.FS,
	codec encoding.Decoder,
) (ch channel.Channel, err error) {
	s, err := fs.Stat("")
	if err != nil {
		return channel.Channel{}, err
	}
	metaF, err := fs.Open(File, os.O_RDONLY)
	if err != nil {
		return channel.Channel{}, err
	}
	defer func() { err = errors.Combine(err, metaF.Close()) }()

	if err = codec.DecodeStream(metaF, &ch); err != nil {
		err = errors.Wrapf(
			err, "error decoding meta in folder for channel %s", s.Name(),
		)
		return channel.Channel{}, errors.Mark(err, ErrInvalid)
	}
	return ch, nil
}
