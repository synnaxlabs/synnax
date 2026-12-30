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
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/x/set"
)

// segmentFiles gives the key of a segment from the channel directory that holds its
// file, for the salvage of a part whose channel records do not read. It lists the
// directories on its first call, and keeps the error of that listing in err.
type segmentFiles struct {
	rp     *repairer
	keys   map[uint64]channel.Key
	err    error
	listed bool
}

// keyOf returns the key of segment when exactly one channel directory holds the file
// `<segment>.seg`. A file set aside or in two directories names no key.
func (f *segmentFiles) keyOf(segment uint64) (channel.Key, bool) {
	if !f.listed {
		f.listed = true
		f.keys, f.err = f.list()
	}
	key, ok := f.keys[segment]
	return key, ok
}

func (f *segmentFiles) list() (map[uint64]channel.Key, error) {
	dirs, err := names.ListDirs(f.rp.fs)
	if err != nil {
		return nil, err
	}
	keys := make(map[uint64]channel.Key)
	twice := set.New[uint64]()
	for _, key := range dirs {
		infos, err := f.rp.fs.List(names.Dir(key))
		if err != nil {
			return nil, err
		}
		for _, info := range infos {
			id, ok := names.ParseNumber(info.Name(), ".seg")
			if !ok {
				continue
			}
			if _, found := keys[id]; found {
				twice.Add(id)
			}
			keys[id] = key
		}
	}
	for id := range twice {
		delete(keys, id)
	}
	return keys, nil
}
