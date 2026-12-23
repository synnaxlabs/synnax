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
	"os"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
)

// File is the name of the metadata file in the directory of a channel.
const File = "meta.json"

// ErrInvalid marks the error of a metadata file that does not decode or validate, or
// that names another channel.
var ErrInvalid = errors.New("invalid channel metadata")

// Read decodes the metadata file in fs with codec. The error wraps ErrInvalid when the
// file does not decode.
func Read(fs fs.FS, codec encoding.Decoder) (ch channel.Channel, err error) {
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
