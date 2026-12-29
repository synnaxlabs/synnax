// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read

import (
	"cmp"
	"context"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// maxKeyReads is the largest number of keys whose records EachRecord reads one key at a
// time. A scan of whole parts is faster for more.
const maxKeyReads = 64

// EachRecord calls f with each live record of keys, which rise. The records of a key
// with a part that it cannot read are not whole: it sends the error to the error
// handler and calls unread with the key. One call at a time scans whole parts, and
// another waits for it until ctx ends.
func (r *Reads) EachRecord(
	ctx context.Context,
	keys []channel.Key,
	f func(key channel.Key, seg state.Segment),
	unread func(key channel.Key),
) error {
	if len(keys) <= maxKeyReads {
		return readRecords(ctx, r.E, keys, f, unread)
	}
	select {
	case r.scan <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-r.scan }()
	return r.E.ScanSegments(keys, f, func(p state.Part, chs []*state.Channel) {
		for i, ch := range chs {
			if ch.MayHold(p.ID) {
				unread(keys[i])
			}
		}
	})
}

// readRecords is EachRecord for few keys. It reads only the chunks of parts that hold
// their records.
func readRecords(
	ctx context.Context,
	e *store.Engine,
	keys []channel.Key,
	f func(key channel.Key, seg state.Segment),
	unread func(key channel.Key),
) error {
	// The registered count keeps the parts that the load names.
	count := e.Register()
	defer e.Unregister(count)
	chs := make([]*state.Channel, len(keys))
	e.State.Load(keys, chs)
	for _, ch := range chs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if ch == nil {
			continue
		}
		for seg := range ch.All() {
			if seg.Part == 0 {
				f(ch.Key, *seg)
			}
		}
		if ch.Oldest == 0 {
			continue
		}
		p := &state.Preload{}
		if _, err := e.Ckpt.Cache().Reaching(
			p,
			ch,
			telem.TimeStampMin,
			telem.TimeStampMax,
			false,
		); err != nil {
			if !errors.Is(err, checkpoint.ErrPartReadFailed) {
				return err
			}
			e.ErrorHandler(err)
			unread(ch.Key)
			continue
		}
		for _, seg := range p.Segments {
			f(ch.Key, seg)
		}
	}
	return nil
}

// DiskSizes returns the size of the file of seg, a segment of key, up to its committed
// length, and the part of it that its samples use. For a segment in an old data file,
// both leave out what other segments use of that file.
func DiskSizes(
	e *store.Engine,
	key channel.Key,
	seg state.Segment,
) (file, live telem.Size) {
	com := e.Files.Committed(key, seg)
	file, live = telem.Size(com.FileOffset(com.Length)), seg.Pointers.Size()
	switch {
	case live == 0:
	case seg.Version == segment.PackedVersion:
		// Its pointers keep the offsets of raw samples, so take the live share of the
		// raw bytes up to the end of the last live sample. Only the footer of the file
		// holds the raw length, so samples deleted after that end count as live.
		last := seg.Pointers.At(seg.Pointers.Len() - 1)
		live = telem.Size(Scale(
			uint64(file), uint64(live), uint64(last.Offset)+uint64(last.Length),
		))
	case seg.Version == segment.ProgressionVersion:
		// Its pointers keep the offsets of raw stamps, so they do not tell how much of
		// the file is deleted.
		live = file
	default:
		live = telem.Size(com.FileOffset(int64(live)))
	}
	return file, live
}

// OldFileSize returns the size of the old data file f.
func OldFileSize(e *store.Engine, f store.OldFile) (telem.Size, error) {
	name := names.Data(f.Key, 0, f.N)
	info, err := e.Files.Data(f.N).Stat(name)
	if err != nil {
		return 0, errors.Wrapf(err, "failed to read the size of old data file %s", name)
	}
	return telem.Size(info.Size()), nil
}

// SegmentsReaching returns the segments of key that no part holds, and the live records
// of the parts of key whose pointers reach the stamps from first to last, in rising
// order of identity. It returns false when the state holds no key. Call it between a
// register and its unregister, which keep the parts that it reads and the files of its
// segments. It returns the errors of checkpoint.Cache.Reaching.
func SegmentsReaching(
	e *store.Engine,
	key channel.Key,
	first, last telem.TimeStamp,
) ([]state.Segment, bool, error) {
	ch := e.LoadChannel(key)
	if ch == nil {
		return nil, false, nil
	}
	parted := ch.Oldest != 0
	segs := make([]state.Segment, 0, ch.Len())
	for s := range ch.All() {
		if !parted || s.Part == 0 {
			segs = append(segs, *s)
		}
	}
	if !parted {
		return segs, true, nil
	}
	p := &state.Preload{}
	if _, err := e.Ckpt.Cache().Reaching(p, ch, first, last, false); err != nil {
		return nil, false, err
	}
	segs = append(segs, p.Segments...)
	slices.SortFunc(
		segs,
		func(a, b state.Segment) int { return cmp.Compare(a.ID, b.ID) },
	)
	return segs, true, nil
}

// SegmentReaching returns the segment id of those that SegmentsReaching returns, and
// false when it is not among them. Call it between a register and its unregister. It
// returns the errors of SegmentsReaching.
func SegmentReaching(
	e *store.Engine,
	key channel.Key,
	id uint64,
	first, last telem.TimeStamp,
) (state.Segment, bool, error) {
	segs, _, err := SegmentsReaching(e, key, first, last)
	if err != nil {
		return state.Segment{}, false, err
	}
	i := slices.IndexFunc(segs, func(s state.Segment) bool { return s.ID == id })
	if i < 0 {
		return state.Segment{}, false, nil
	}
	return segs[i], true, nil
}

// CopySize returns the size of the file of a raw copy of live stream bytes of seg, a
// version 0 segment of key.
func CopySize(
	e *store.Engine,
	key channel.Key,
	seg state.Segment,
	live int64,
) telem.Size {
	if live == 0 {
		return 0
	}
	com := e.Files.Committed(key, seg)
	com.Bare, com.Version = false, segment.VersionOf(seg.DataType)
	blocks := (live + segment.BlockSize - 1) / segment.BlockSize
	return telem.Size(com.FileOffset(blocks * segment.BlockSize))
}
