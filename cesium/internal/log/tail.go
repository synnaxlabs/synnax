// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log

// tail is the end of the frames of a log, where the next frame goes on.
type tail struct {
	// seq is the sequence of the next entry.
	seq uint64
	// lastSeq is the sequence of the last frame written, which a frame that starts in
	// its last block does not cover.
	lastSeq uint64
	// prevCRC is the crc field that the next frame links to.
	prevCRC uint32
	// lastEnd is the end of the last frame, and prevEnd the end of the frame before.
	prevEnd, lastEnd int64
}

// nextStart returns where the next frame with entries starts. It starts where the last
// frame ends, unless the block there holds a frame before the last one, which the last
// one's sync confirmed.
func (t *tail) nextStart() int64 {
	block := t.lastEnd &^ (BlockSize - 1)
	if t.lastEnd == block || t.prevEnd <= block {
		return t.lastEnd
	}
	return block + BlockSize
}

// add moves t past f, a synced frame of size bytes at start. It returns a sequence
// below which every entry is covered, as Config.OnCovered gets it.
func (t *tail) add(f Frame, start, size int64) uint64 {
	covered := f.Sequence
	if start%BlockSize != 0 {
		covered = t.lastSeq
	}
	t.lastSeq = f.Sequence
	t.seq += uint64(f.Count)
	t.prevCRC = f.CRC
	t.prevEnd, t.lastEnd = t.lastEnd, start+size
	return covered
}
