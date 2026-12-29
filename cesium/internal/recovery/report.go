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
	"cmp"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/x/telem"
)

// Report is what a repair of the pointer log layout found in a root, and what it did.
// Each list is in rising order of key and segment, or of sequence, so the reports of
// two repairs of one root compare equal.
type Report struct {
	// BadFiles holds each lost log, with one line for a run of missing logs, and, when
	// no head of the root passes its checks, each other head, log, and part file that
	// the repair does not load, by name.
	BadFiles []BadFile
	// Revived holds, by key, the segments that the repair loads from the parts older
	// than its oldest log. Only a lost head held a delete between the two, so samples
	// that it deleted can be back.
	Revived []Revived
	// BadFrames holds each bad frame of the logs that a valid frame or a later log
	// follows, in log order. A root with none, no bad part, no bad file, and no buried
	// segment opens, unless Refused is true.
	BadFrames []BadFrame
	// BadParts holds each part of the head that does not read, or each part file of a
	// root whose heads and logs are lost, in order of identity. The repair writes the
	// records of the other parts to its head, or to new parts, so its head names no
	// part of the head before it. It renames the file of each bad part
	// <P>.part.damaged. It keeps each live record of a bad part that reads, and
	// Unrecovered lists the file of each segment whose record in a bad part does not.
	BadParts []BadPart
	// Unread holds each channel of a bad part with records that do not read, by part,
	// then key, unless a dead mark, a kill, a Drop of its key, or a delete of the whole
	// time range of the part after the head covers them. The channel can lack samples
	// in the time range of the part.
	Unread []Unread
	// Rebuilt holds each extent of the bad frames that the repair places. The
	// extents of one clock write share a fresh alignment, or the alignment of the
	// samples in the copy of a clock segment whose file is gone.
	Rebuilt []RepairExtent
	// Unplaced holds each extent that the repair does not place, with why: an extent
	// in a segment file, or the committed bytes that a file cut short lacks. The latter
	// has the samples and the time range of the pointers that reach past the end of the
	// file.
	Unplaced []RepairExtent
	// Tails holds the last block of each segment whose last commit was in a bad frame,
	// which nothing checks.
	Tails []RepairExtent
	// Unrecovered holds each segment file that the repair cannot place, which it
	// renames <S>.seg.unrecovered unless an earlier repair did.
	Unrecovered []RepairFile
	// LostUnits holds, in order of key, each channel with a segment that the repair
	// places by its checksums, which do not cover its unit. The samples of the segment
	// get telem.UnknownUnit, also when they had no unit.
	LostUnits []channel.Key
	// Unnamed lists the old data files that no segment names after repair, by key
	// and file number. Their paths are relative to the root. Each file stays in place.
	Unnamed []string
	// Removed holds each segment whose file is gone, which leaves the state.
	Removed []RepairSegment
	// Untimed holds each extent of data that leaves the state because no segment of
	// its clock holds its stamps any more, as after a clock segment of Removed. Its
	// bytes stay in its file.
	Untimed []RepairExtent
	// Buried holds each sealed segment of the head with no pointer, which leaves the
	// state.
	Buried []RepairSegment
	// Lost holds the records of the bad frames, as far as they decode. A repair never
	// applies them.
	Lost []RepairRecord
	// Refused is true when a Seal with no damage before it breaks a rule: no bad frame,
	// no bad part, and a head that passes its checks. The root does not open, and the
	// repair skips each such Seal.
	Refused bool
	// Skipped holds each record of a valid frame that breaks a rule, which the repair
	// skips. Reason names the rule. A repair skips only the channels of a Commit that
	// break a rule, unless the rule covers the whole Commit. Unplaced lists the samples
	// that it skips.
	Skipped []RepairRecord
	// Repaired is true when the repair committed.
	Repaired bool
	// Generation is the generation of the log that a committed repair wrote, or 0.
	Generation uint64
}

// needed reports whether the root of r needs a repair to open.
func (r *Report) needed() bool {
	return len(r.BadFiles) > 0 || len(r.BadFrames) > 0 || len(r.BadParts) > 0 ||
		len(r.Buried) > 0 || r.Refused
}

// sort sorts each list of r.
func (r *Report) sort() {
	for _, list := range [][]RepairExtent{r.Rebuilt, r.Unplaced, r.Tails, r.Untimed} {
		slices.SortStableFunc(list, func(a, b RepairExtent) int {
			return cmp.Or(
				cmp.Compare(a.Key, b.Key),
				cmp.Compare(a.Segment, b.Segment),
				cmp.Compare(a.TimeRange.Start, b.TimeRange.Start),
			)
		})
	}
	slices.SortFunc(r.Unrecovered, func(a, b RepairFile) int {
		return cmp.Or(cmp.Compare(a.Key, b.Key), cmp.Compare(a.Segment, b.Segment))
	})
	for _, list := range [][]RepairSegment{r.Removed, r.Buried} {
		slices.SortFunc(list, func(a, b RepairSegment) int {
			return cmp.Or(cmp.Compare(a.Key, b.Key), cmp.Compare(a.Segment, b.Segment))
		})
	}
	slices.SortFunc(r.BadFiles, func(a, b BadFile) int {
		return cmp.Compare(a.File, b.File)
	})
	slices.SortStableFunc(r.Skipped, func(a, b RepairRecord) int {
		return cmp.Compare(a.Sequence, b.Sequence)
	})
}

// BadFrame is a bad frame of a log, which a valid frame or a later log follows.
type BadFrame struct {
	// Generation is the generation of the log, and Offset the end of the valid frame
	// before the bad frame, where the bad bytes can start.
	Generation, Offset uint64
	// FirstSequence and LastSequence are the sequences of the entries that the frame
	// held: those between its neighbors.
	FirstSequence, LastSequence uint64
	// Name is the name that a committed repair gave the log, or empty.
	Name string
}

// BadPart is a part of the checkpoint that a repair cannot read.
type BadPart struct {
	// ID is the identity of the part, and TimeRange the time range of its samples.
	ID        uint64
	TimeRange telem.TimeRange
	// Reason says why the part does not read.
	Reason string
	// Name is the name that a repair gave the file of the part, or empty.
	Name string
}

// Unread is a channel of a bad part with live records that a repair does not read.
type Unread struct {
	Key channel.Key
	// Part is the identity of the part.
	Part uint64
	// Segments is the number of records that do not read, or 0 when it is not known.
	Segments int
	// TimeRange is the time range of the samples of the part.
	TimeRange telem.TimeRange
}

// BadFile is a head, a log, or a part file that a repair does not load, or a log that
// is missing, with each missing log right after it.
type BadFile struct {
	// File is the name of the file in the root.
	File string
	// Reason says why the repair does not load it.
	Reason string
	// Name is the name that a committed repair gave the file, or empty, as for a file
	// that is missing.
	Name string
}

// CommittedError is the error of a repair that failed after its commit point. The
// database opens, and Report is what the repair wrote.
type CommittedError struct {
	// Report is the report of the committed repair.
	Report Report
	// Err names each damaged file that the repair did not set aside.
	Err error
}

// Error implements error.
func (e CommittedError) Error() string { return e.Err.Error() }

// Unwrap returns Err.
func (e CommittedError) Unwrap() error { return e.Err }

// Revived is what a repair loads of a key from the parts older than its oldest log.
type Revived struct {
	Key channel.Key
	// Segments is the number of segments.
	Segments int
	// TimeRange holds every sample of the segments.
	TimeRange telem.TimeRange
}

// RepairExtent is an extent of samples of a segment that a repair lists.
type RepairExtent struct {
	Key     channel.Key
	Segment uint64
	file    uint16
	// Bytes and Samples are the size of the extent, in stream bytes and in samples.
	Bytes   telem.Size
	Samples int64
	// TimeRange is the time range of the samples, or the zero range when it is not
	// known.
	TimeRange telem.TimeRange
	// Open is true for an extent that no later record ends, which can hold samples that
	// a writer wrote and never committed.
	Open bool
	// Reason says why the repair does not place the extent, or is empty.
	Reason string
}

// Filename returns the name of the segment file of r in the root before the repair.
func (r RepairExtent) Filename() string {
	return names.Data(r.Key, r.Segment, r.file)
}

// RepairFile is a segment file that a repair lists, or a version 0 segment in an old
// data file, which other segments share.
type RepairFile struct {
	// Key is the key of the directory of the file, and Segment the identity of the
	// segment.
	Key     channel.Key
	Segment uint64
	file    uint16
	// Bytes is the size of the file, or the committed length of a version 0 segment.
	Bytes telem.Size
	// Reason says why the repair lists the file.
	Reason string
	// Name is the name of the file after a committed repair, or empty, as for an old
	// data file, which stays in place.
	Name string
}

// Filename returns the name of the file of f in the root before the repair.
func (f RepairFile) Filename() string {
	return names.Data(f.Key, f.Segment, f.file)
}

// RepairSegment is a segment that a repair lists.
type RepairSegment struct {
	Key     channel.Key
	Segment uint64
	file    uint16
	// TimeRange is the time range of its samples, or the zero range when it holds none.
	TimeRange telem.TimeRange
}

// Filename returns the name of the file of s in the root before the repair.
func (s RepairSegment) Filename() string {
	return names.Data(s.Key, s.Segment, s.file)
}

// RepairRecord is a record of a log that a repair lists.
type RepairRecord struct {
	// Sequence is the sequence of the entry of the record.
	Sequence uint64
	// Kind names the record, such as Tombstone or Commit, or is empty when none
	// decodes.
	Kind string
	// Key is the key that the record names, or 0.
	Key channel.Key
	// TimeRange is the time range that the record names, or the zero range.
	TimeRange telem.TimeRange
	// Reason says why the repair lists the record.
	Reason string
}
