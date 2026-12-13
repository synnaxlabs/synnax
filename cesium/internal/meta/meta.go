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
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
)

// File is the name of the metadata file in the directory of a channel.
const File = "meta.json"

// ErrInvalid marks the error of a metadata file that does not decode or validate, or
// that names another channel. It wraps place.ErrCorrupt.
var ErrInvalid = errors.Wrap(place.ErrCorrupt, "invalid channel metadata")

// ErrIgnoreChannel lets callers know that this channel is no longer valid and should be
// ignored when opening a DB.
var ErrIgnoreChannel = errors.New("channel should be ignored")

// Load reads the metadata file in fsys, which holds the channel key, and migrates it to
// the current version in memory. The record keeps its stored version. It returns
// ErrIgnoreChannel when the migration ignores the channel. The error wraps ErrInvalid
// when the file does not decode or validate, or names a channel other than key.
func Load(
	ctx context.Context,
	fsys fs.FS,
	key channel.Key,
	codec encoding.Decoder,
) (channel.Channel, error) {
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
	if state.Channel.Key != key {
		return channel.Channel{}, errors.Mark(errors.Newf(
			"metadata names channel <%d> in the directory of channel <%d>",
			state.Channel.Key,
			key,
		), ErrInvalid)
	}
	return state.Channel, nil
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
	return fs.WriteFile(fsys, File, data)
}

// Read decodes the metadata file in fs with codec. The error wraps ErrInvalid when the
// file does not decode.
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
