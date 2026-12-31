// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/synnax/pkg/storage"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

type diskFS struct {
	vfs.FS
	usage vfs.DiskUsage
}

// GetDiskUsage implements vfs.FS.
func (f diskFS) GetDiskUsage(string) (vfs.DiskUsage, error) { return f.usage, nil }

// OnDisk returns the configuration of a storage layer that keeps its files in memory
// and finds them on a disk with the given size and free space.
func OnDisk(size, free telem.Size) storage.LayerConfig {
	return storage.LayerConfig{
		InMemory: new(false),
		Dirname:  "data",
		Version:  "0.0.0",
		KVFS: diskFS{FS: vfs.NewMem(), usage: vfs.DiskUsage{
			AvailBytes: uint64(free),
			TotalBytes: uint64(size),
		}},
		TSFS: xfs.NewMem(),
	}
}
