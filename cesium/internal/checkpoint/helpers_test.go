// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint_test

import (
	"slices"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/state"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

// readParts returns a cache of the parts that h names in fs, with their index, where s
// is the state that checkpoint.Read returns with h.
func readParts(
	fs xfs.FS,
	h checkpoint.Header,
	s *state.Snapshot,
) (*checkpoint.Cache, *checkpoint.Index) {
	GinkgoHelper()
	x := checkpoint.NewIndex(h, s)
	return MustSucceed(checkpoint.New(checkpoint.Config{
		FS:         fs,
		DB:         h.DB,
		LogSize:    logSize,
		OnPrepared: func(uint64, error) {},
		OnFailed:   noFailure,
		Executor:   goExec,
		Parts:      x,
	})).Cache(), x
}

// loadParts adds to s, the state that checkpoint.Read returns with h, the segments of
// its live records in the parts that h names, and returns the index of the parts.
func loadParts(
	fs xfs.FS,
	h checkpoint.Header,
	s *state.Snapshot,
) *checkpoint.Index {
	GinkgoHelper()
	cache, x := readParts(fs, h, s)
	for i, ch := range s.Channels {
		if ch.Oldest == 0 {
			continue
		}
		kills := slices.DeleteFunc(
			slices.Clone(s.Kills),
			func(k state.Kill) bool { return k.Key != ch.Key },
		)
		s.Channels[i] = ch.WithRecords(MustSucceed(
			cache.Range(ch.Key, x.Parts(), ch.Oldest, ch.Newest, kills),
		))
	}
	return x
}
