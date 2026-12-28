// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage

import (
	"path"

	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

// Folder returns the file system of the folder name in the storage directory, which
// holds files of another layer. It creates the folder when there is none. The Layer
// never reads or removes what is in it.
func (s *Layer) Folder(name string) (xfs.FS, error) {
	return s.checkpoints.fs.Sub(path.Join(s.checkpoints.cfg.Dirname, name))
}

// CheckRoom returns an error that wraps ErrDiskFull when a file of size would take the
// disk of the storage directory below twice LayerConfig.DiskReserve. Saving stops at
// the
// reserve itself, so a file that nobody waits for must leave room for a recording. The
// check reserves nothing, so it cannot see what other writes take later.
func (s *Layer) CheckRoom(size telem.Size) error {
	c := s.checkpoints
	return checkRoom(c.cfg, c.kvFS, c.cfg.Dirname, backgroundReserve, uint64(size))
}
