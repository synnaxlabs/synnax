// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// All included pebble code is copyrighted by the cockroachdb team, and is licensed
// under the BSD 3-Clause License. See the repository file license/BSD-3-Clause.txt for
// more information.

package pebblekv

import (
	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/bloom"
	"github.com/cockroachdb/pebble/v2/vfs"
	"github.com/synnaxlabs/x/telem"
)

// Options returns Pebble options tuned for read-heavy workloads. The DB uses fs for its
// files, cache as its block cache, and logger for its log and events.
func Options(fs vfs.FS, cache *pebble.Cache, logger pebble.Logger) *pebble.Options {
	ev := pebble.MakeLoggingEventListener(logger)
	opts := &pebble.Options{
		FS:                 fs,
		FormatMajorVersion: pebble.FormatNewest,
		EventListener:      &ev,
		Logger:             logger,
		Cache:              cache,
		// 128 MB (up from 4 MB default)
		MemTableSize: uint64(128 * telem.Megabyte),
		// Allow more mem-tables in memory
		MemTableStopWritesThreshold: 4,
		// Trigger compaction earlier for better read performance
		L0CompactionThreshold:     2,
		L0CompactionFileThreshold: 500,
		L0StopWritesThreshold:     12,
		// Allow more open files (up from 1000)
		MaxOpenFiles: 10000,
		BytesPerSync: int(telem.Megabyte * 2),
		// No background WAL syncs. Each commit still syncs the WAL.
		WALBytesPerSync: 0,
	}

	// Configure per-level options for optimal read performance
	for i := range opts.Levels {
		opts.Levels[i].BlockSize = 32 << 10                  // 32 KB blocks (up from 4 KB)
		opts.Levels[i].IndexBlockSize = 256 << 10            // 256 KB index blocks
		opts.Levels[i].FilterPolicy = bloom.FilterPolicy(10) // 10 bits per key
		opts.Levels[i].FilterType = pebble.TableFilter
	}

	// Set target file sizes for each level
	opts.TargetFileSizes[0] = int64(telem.Megabyte * 64)
	for i := 1; i < len(opts.TargetFileSizes); i++ {
		opts.TargetFileSizes[i] = opts.TargetFileSizes[i-1] * 10 // 10x growth per level
	}
	return opts
}
