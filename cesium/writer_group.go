// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"context"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

type unaryWriterState struct {
	unary.Writer
	lastWriteCall int
	// uncommitted is true when a write landed in the channel and no commit of the group
	// stored the channel since.
	uncommitted bool
	// askedTo samples from the stamp askedRef are the samples that the last commit of
	// the channel asked to store, in a group that does not write its index. Close
	// stores the ones that the clock stamps by then.
	askedRef telem.TimeStamp
	askedTo  int64
}

// idxWriter is a writer to a set of channels that all share the same index.
type idxWriter struct {
	internal map[ChannelKey]*unaryWriterState
	idx      struct {
		// Index is the index used to resolve timestamps for domains in the DB.
		*index.Domain
		// ch is the channel of the index.
		ch channel.Channel
		// db is the unary database of the index channel. Consulted for the current
		// write cursor when this group does not write the index itself.
		db *unary.DB
		// highWaterMark is the last timestamp written to the index. Drives commit
		// resolution (resolveCommitEnd). Only relevant when writingToIdx is true.
		highWaterMark telem.TimeStamp
	}
	numWriteCalls int
	// sampleCount is the total number of samples written to the index as if it were a
	// single logical channel. i.e. N channels with M samples will result in a sample
	// count of M.
	sampleCount int64
	// landedCount is the sample count through the last write that put samples in the
	// group. A skipped series takes positions past it with no samples.
	landedCount int64
	start       telem.TimeStamp
	// unstored is true when the channels of the group store no samples.
	unstored bool
	// anchor is the alignment of the group's first sample, set only for a group that
	// does not store or does not write the index. A group that does not store anchors
	// on a new alignment domain of the index, so that no stored sample takes its
	// alignments. Any other group anchors on the index write cursor at its first write.
	// Each later write is at anchor plus the samples written since.
	anchor telem.Alignment
	// anchorSet reports whether anchor has been resolved.
	anchorSet bool
	// writingToIdx is true when the Write is writing to the index channel. This is
	// typically true, which allows us to avoid unnecessary lookups.
	writingToIdx bool
	// hasUncommittedData tracks whether new data has been written since the last
	// successful commit. This prevents stale commits when another writer of the claim
	// advances the domain writer's prevCommit beyond this writer's highWaterMark.
	hasUncommittedData bool
	// pending holds each channel whose samples a skip held back. A write that skips a
	// channel and lands in none holds back every channel when the group has uncommitted
	// samples. A later Commit with no new samples commits only these channels, and
	// leaves each one that a commit stored.
	pending set.Set[ChannelKey]
	// promised holds each data channel that a held commit answered commit for, with no
	// write in it since, until a commit stores its samples.
	promised set.Set[ChannelKey]
	// writeSkipped is true when a write skipped a channel of the group, landed in none,
	// and no later write landed in the group. The next Commit then commits nothing.
	writeSkipped bool
	// held holds the data channels that a write skipped while it landed in another
	// channel of the group, with no later write landing in them. A commit commits their
	// samples through the stamp of their own last sample, and skips one that skip holds
	// only while it has uncommitted samples.
	held set.Set[ChannelKey]
	// lastCommitEnd stores the end timestamp from the last successful commit,
	// returned when Commit is called with no new data to commit.
	lastCommitEnd telem.TimeStamp
	// group shows every channel of a commit to readers in one step. Every commit of the
	// writer that runs under a claim lock is in group, and the writer publishes group
	// once it holds no claim lock, so a history handler may call the DB.
	group domain.Group
}

// resolveAlignment returns the alignment for the current write when no index series is
// available to establish it, and for each index series of a group that does not store.
// A group that stores and writes the index takes the index's cursor directly. Any other
// group anchors once and offsets by the number of samples it has written since, so the
// index is consulted once per writer rather than once per write.
func (w *idxWriter) resolveAlignment() (telem.Alignment, error) {
	if w.writingToIdx && !w.unstored {
		return w.idx.db.WriteCursor(w.start)
	}
	if !w.anchorSet {
		var err error
		if w.unstored {
			w.anchor, err = w.idx.db.NewAlignment()
		} else {
			w.anchor, err = w.idx.db.WriteCursor(w.start)
		}
		if err != nil {
			return 0, err
		}
		w.anchorSet = true
	}
	return w.anchor.AddSamples(uint32(w.sampleCount)), nil
}

// indexWrite is what writing the index series of a frame establishes for the data
// series of the frame.
type indexWrite struct {
	alignment telem.Alignment
	timeRange telem.TimeRange
	// stamps locates the index series in the index, or is zero when the group did not
	// write it.
	stamps  unary.Stamps
	written bool
	skipped bool
}

func (w *idxWriter) write(
	ctx context.Context,
	skip func(ChannelKey) bool,
	excluded *[]ChannelKey,
	fr Frame,
) (Frame, error) {
	w.numWriteCalls++
	if err := w.validateWrite(fr); err != nil {
		return fr, err
	}
	// Pass 1: the index channel establishes the alignment for the whole frame. Its
	// sample position is the space every channel it indexes is expressed in, so it must
	// be written before any of them.
	idx, err := w.writeIndex(ctx, skip, excluded, fr)
	if err != nil {
		return fr, err
	}
	var (
		skipped                = idx.skipped
		alignment              = idx.alignment
		alignmentSet           = idx.written
		incrementedSampleCount = idx.written
		landed                 = idx.written
		// position is the position of the first sample of the write, from the start of
		// a group that does not write its index. The first data series moves
		// sampleCount past it.
		position = w.sampleCount
	)
	// Pass 2: every data channel is stamped with the index's alignment rather than its
	// own position in its own domain. The alignment is resolved lazily so a frame that
	// touches none of this group's data channels costs nothing.
	for i, key := range fr.RawKeys() {
		uWriter, series, ok := w.dataSeries(fr, i, key)
		if !ok {
			continue
		}
		// A skipped index leaves no position for these samples, so the group waits.
		if idx.skipped {
			*excluded = append(*excluded, key)
			continue
		}
		if !alignmentSet {
			if alignment, err = w.resolveAlignment(); err != nil {
				return fr, err
			}
			alignmentSet = true
		}
		series, keySkipped, err := w.writeDataSeries(
			ctx, uWriter, series, alignment, position, idx, skip,
		)
		if err != nil {
			return fr, err
		}
		// A skipped series still takes its positions, so the next write of the group
		// lands at its own stamps after control moves back to it.
		if !incrementedSampleCount {
			w.countSamples(alignment, series.Len())
			incrementedSampleCount = true
		}
		if keySkipped {
			*excluded = append(*excluded, key)
			skipped = true
			continue
		}
		landed = w.landSeries(key, uWriter) || landed
		fr.SetRawSeriesAt(i, series)
	}
	if skipped {
		w.holdSkipped(landed, *excluded)
	}
	return fr, nil
}

// writeDataSeries writes series of a data channel, stamped with a, after the index
// write idx. When the domain of uWriter is at another position, it writes series after
// the gap. It returns series with the alignment of its first sample written and the
// time range of idx, and true when skip holds a channel.
func (w *idxWriter) writeDataSeries(
	ctx context.Context,
	uWriter *unaryWriterState,
	series telem.Series,
	a telem.Alignment,
	position int64,
	idx indexWrite,
	skip func(ChannelKey) bool,
) (telem.Series, bool, error) {
	if idx.written {
		uWriter.SetDomainStart(idx.timeRange.Start)
	}
	written, skipped, err := uWriter.WriteAtUnless(ctx, series, a, idx.stamps, skip)
	if errors.Is(err, unary.ErrMisaligned) {
		written, skipped, err = w.writeAfterGap(
			ctx, uWriter, series, a, position, idx.stamps, skip,
		)
	}
	if err != nil {
		return telem.Series{}, false, err
	}
	series.Alignment = written
	if idx.written {
		series.TimeRange = idx.timeRange
	}
	return series, skipped, nil
}

// holdSkipped holds back the write when it landed in no channel, and else holds each
// data channel of excluded that it skipped.
func (w *idxWriter) holdSkipped(landed bool, excluded []ChannelKey) {
	if landed {
		w.hold(excluded)
		return
	}
	w.holdBack()
}

// landSeries marks key as landed when the last write of uWriter lands, and reports
// whether it did. A dropped write lands when it joined a domain that holds samples, as
// the commits of the writer still commit that domain.
func (w *idxWriter) landSeries(key ChannelKey, uWriter *unaryWriterState) bool {
	if _, n := uWriter.WrittenTo(); uWriter.Dropped() && n == 0 {
		return false
	}
	w.landed(key)
	uWriter.uncommitted = true
	return true
}

// writeAfterGap writes series, stamped with a, after another holder of the claim of
// uWriter wrote its domain to another position, or when the domain holds no samples
// after an earlier write of the group wrote or skipped the channel. It restarts the
// domain and writes series there. When series comes with no stamps, and the index does
// not stamp the samples of the domain or the first sample of series yet, it writes
// series at the next position of the domain instead, and the writer reports once that
// those samples read at the wrong stamps, unless it drops series. It returns the
// alignment of the first sample written, and true when skip holds a channel.
func (w *idxWriter) writeAfterGap(
	ctx context.Context,
	uWriter *unaryWriterState,
	series telem.Series,
	a telem.Alignment,
	position int64,
	stamps unary.Stamps,
	skip func(ChannelKey) bool,
) (telem.Alignment, bool, error) {
	written, skipped, err := w.restartAt(
		ctx,
		uWriter,
		series,
		a,
		position,
		stamps,
		skip,
	)
	if unstamped := err; stamps.Count == 0 &&
		(errors.Is(unstamped, index.ErrDiscontinuous) ||
			errors.Is(unstamped, domain.ErrRangeNotFound)) {
		return uWriter.AppendAtUnless(ctx, series, a, stamps, skip, errors.Wrapf(
			unstamped,
			"wrote samples of the writer that starts at %s at the next position of a "+
				"domain, as the index does not stamp them or the domain yet, so they "+
				"read at the wrong stamps",
			w.start,
		))
	}
	if err != nil || skipped {
		return 0, skipped, err
	}
	return written, false, nil
}

// restartAt writes series, stamped with a, at the start of a new domain of the data
// channel of uWriter, after it commits and ends the domain there. A group that writes
// its index commits the index first, through the stamps before this write, under the
// index claim's lock, and holds that lock through the data restart, so no holder writes
// the index between them. Readers see the index commit before the data restart, which
// finds its end through it. They see the data commit once restartAt returns, or later
// when it waits for the group of another writer. When the index does not stamp the
// samples of the domain yet, a group that writes its index ends the domain at the
// samples that the index stamps. When the stamps of series hold the start of the domain
// or a stamp of the samples that the end keeps, it instead returns an error that wraps
// index.ErrDiscontinuous, and changes no domain of a data channel. A group that does
// not write its index returns an error that wraps index.ErrDiscontinuous or
// domain.ErrRangeNotFound, and changes no domain of a data channel, when the index does
// not stamp the samples of the domain or the first stamp of the new domain yet. It
// starts the new domain at the stamp of position, the position of the first sample of
// series. It returns the alignment of the first sample written, and true when skip
// holds a channel.
func (w *idxWriter) restartAt(
	ctx context.Context,
	uWriter *unaryWriterState,
	series telem.Series,
	a telem.Alignment,
	position int64,
	stamps unary.Stamps,
	skip func(ChannelKey) bool,
) (written telem.Alignment, skipped bool, err error) {
	// A group that writes its index set the start of the new domain with the write.
	var start telem.TimeStamp
	if !w.writingToIdx {
		start = w.start
		if position > 0 {
			if start, err = w.stamp(ctx, w.start, position); err != nil {
				return 0, false, err
			}
		}
	}
	// The commits of a restart wait in the group, which reports their history changes
	// once no claim lock is held, so a history handler may call the DB.
	defer w.group.Publish(ctx)
	restart := func() (err error) {
		written, skipped, err = uWriter.RestartAtUnless(
			ctx,
			start,
			series,
			a,
			stamps,
			&w.group,
			skip,
		)
		return err
	}
	if !w.writingToIdx {
		if err = restart(); err != nil || skipped {
			return 0, skipped, err
		}
		return written, false, nil
	}
	// The stamps of this write stay uncommitted until its data commits, so the index
	// commits only through the stamps before it.
	idxW := w.internal[w.idx.ch.Key]
	// The end of the domain resolves through the stamps that the index commits, which a
	// lookup sees once the group reveals them.
	revealThenRestart := func() error {
		w.group.Reveal()
		return restart()
	}
	indexSkipped, err := idxW.CommitBeforeLastWriteUnless(
		ctx,
		&w.group,
		skip,
		revealThenRestart,
	)
	if err != nil || skipped || indexSkipped {
		return 0, skipped || indexSkipped, err
	}
	return written, false, nil
}

// holdBack ends the uncommitted data of a write that skipped a channel and landed in
// none. The uncommitted samples of each channel stay pending for a later commit.
func (w *idxWriter) holdBack() {
	if w.hasUncommittedData {
		w.holdAll()
	}
	w.hasUncommittedData = false
	w.writeSkipped = true
}

// hold records that a write skipped each data channel of keys while it landed in
// another channel of the group.
func (w *idxWriter) hold(keys []ChannelKey) {
	if w.held == nil {
		w.held = make(set.Set[ChannelKey], len(keys))
	}
	for _, key := range keys {
		w.held.Add(key)
	}
}

// holdAll makes every channel of the group pending.
func (w *idxWriter) holdAll() {
	if w.pending == nil {
		w.pending = make(set.Set[ChannelKey], len(w.internal))
	}
	for key := range w.internal {
		w.pending.Add(key)
	}
}

// dataSeries returns the series at raw position i of fr and the writer of its data
// channel key. It returns false when the series is excluded or empty, or when the group
// does not write key as a data channel.
func (w *idxWriter) dataSeries(
	fr Frame,
	i int,
	key ChannelKey,
) (*unaryWriterState, telem.Series, bool) {
	if key == w.idx.ch.Key || fr.ShouldExcludeRaw(i) {
		return nil, telem.Series{}, false
	}
	series := fr.RawSeriesAt(i)
	if series.Len() == 0 {
		return nil, telem.Series{}, false
	}
	uWriter, ok := w.internal[key]
	return uWriter, series, ok
}

// writeIndex writes the index series of fr when the group writes its index. When skip
// holds the index, it adds the index to excluded and returns with skipped set.
func (w *idxWriter) writeIndex(
	ctx context.Context,
	skip func(ChannelKey) bool,
	excluded *[]ChannelKey,
	fr Frame,
) (idx indexWrite, err error) {
	if !w.writingToIdx {
		return idx, nil
	}
	for i, key := range fr.RawKeys() {
		if key != w.idx.ch.Key || fr.ShouldExcludeRaw(i) {
			continue
		}
		series := fr.RawSeriesAt(i)
		uWriter, ok := w.internal[key]
		if series.Len() == 0 || !ok {
			return idx, nil
		}
		if err = w.validateIndexSeries(series); err != nil {
			return idx, err
		}
		first := series.ValueAt[telem.TimeStamp](0)
		uWriter.SetDomainStart(first)
		if idx.alignment, idx.skipped, err = w.writeIndexSeries(
			ctx,
			uWriter,
			series,
			skip,
		); err != nil {
			return idx, err
		}
		if idx.skipped {
			*excluded = append(*excluded, key)
			return idx, nil
		}
		idx.written = true
		w.idx.highWaterMark = series.ValueAt[telem.TimeStamp](-1)
		ref, n := uWriter.WrittenTo()
		idx.stamps = unary.Stamps{
			First: first,
			Last:  w.idx.highWaterMark,
			Ref:   ref,
			At:    n - series.Len(),
			Count: series.Len(),
		}
		w.sampleCount = int64(idx.alignment.SampleIndex()) + series.Len()
		w.landed(key)
		series.Alignment = idx.alignment
		// The index series carries the timestamps for the whole group, so data series
		// can be stamped with a real time range without consulting the index on disk.
		idx.timeRange = telem.TimeRange{Start: first, End: w.idx.highWaterMark + 1}
		series.TimeRange = idx.timeRange
		fr.SetRawSeriesAt(i, series)
		return idx, nil
	}
	return idx, nil
}

// writeIndexSeries writes the index series at the next position of the index, or at the
// group's own alignments when the group does not store.
func (w *idxWriter) writeIndexSeries(
	ctx context.Context,
	uWriter *unaryWriterState,
	series telem.Series,
	skip func(ChannelKey) bool,
) (telem.Alignment, bool, error) {
	if !w.unstored {
		return uWriter.WriteUnless(ctx, series, skip)
	}
	a, err := w.resolveAlignment()
	if err != nil {
		return 0, false, err
	}
	return uWriter.WriteAtUnless(ctx, series, a, unary.Stamps{}, skip)
}

// countSamples records the n samples of the first data series a write stamps with
// alignment, written or skipped. A data channel's alignment is expressed in its index's
// sample space, so it does not report a position measured from this writer's start.
// resolveCommitEnd needs that measurement, so the group counts its own.
func (w *idxWriter) countSamples(alignment telem.Alignment, n int64) {
	if w.writingToIdx {
		w.sampleCount = int64(alignment.SampleIndex()) + n
	} else {
		w.sampleCount += n
	}
}

// landed records that a write put samples in the channel key of the group.
func (w *idxWriter) landed(key ChannelKey) {
	w.hasUncommittedData = true
	w.writeSkipped = false
	if len(w.held) > 0 {
		delete(w.held, key)
	}
	delete(w.promised, key)
	w.landedCount = w.sampleCount
}

// Commit commits every channel of the group except the channels for which skip returns
// true. It leaves a channel, and does not call skip for it, when a commit after the
// last write to the channel stored its samples through the end of the commit. It
// returns true when it skipped a channel and the group had samples to commit. A later
// commit stores the samples of a skipped channel. With no new samples, it commits only
// the channels whose samples a skip held back. With none held back either, it stores
// only the samples that closed holders handed to a shared data domain of the group and
// that the index stamps by then, and returns the end of the last commit. The first
// commit after a write that skipped a channel and landed in none commits nothing and
// returns the end of the last commit. So does a commit that leaves every channel of the
// samples that a skipped channel held back, and a commit of a group whose clock stamps
// none of its samples yet. When the clock stamps only the first samples of a channel,
// the commit stores those and keeps the rest for a later commit. After a write that
// skipped a data channel and landed in another, a commit stores the samples of the
// skipped channel through the stamp of its own last sample. A channel that a held
// commit promised commits its promised samples until a write lands in it, as a prompt
// commit would have committed them. A later commit asks skip for each other channel.
func (w *idxWriter) Commit(
	ctx context.Context,
	skip func(ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	if w.writeSkipped {
		w.writeSkipped = false
		return w.lastCommitEnd, false, nil
	}
	if w.sampleCount == 0 || (!w.hasUncommittedData && len(w.pending) == 0) {
		return w.commitHanded(ctx, skip)
	}
	heldBack := !w.hasUncommittedData
	end, partial, stamped, err := w.resolveCommitEnd(ctx)
	if w.unstampedUnstored(err) {
		w.hasUncommittedData = false
		return w.lastCommitEnd, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if !stamped {
		return w.holdUnstamped(ctx, skip)
	}
	// because the range is exclusive, we need to add 1 nanosecond to the end
	end.Lower++
	// No reader sees the commit before each data channel that is not held or undecided
	// has committed. A held channel, an undecided one, and each channel of an unstored
	// group commit after the group reveals the index, as commitData and commitUndecided
	// do, so a read can find the index stamps before the samples of such a channel,
	// never the reverse. A data commit that waits for the group of another writer also
	// shows after the index, once that group publishes. The group's history changes
	// wait for this Publish, which runs with no claim lock held, so a history handler
	// may call the DB.
	defer w.group.Publish(ctx)
	// The index persists first: after a restart, a reader resolves a data domain
	// through the index. A skipped index leaves its data channels with no stamps of
	// this writer, so the group waits.
	var (
		indexSkipped, committed bool
		skipped                 set.Set[ChannelKey]
	)
	if w.writingToIdx {
		skipped, indexSkipped, committed, err = w.commitThroughIndex(
			ctx,
			end.Lower,
			skip,
			heldBack,
		)
	} else {
		skipped, committed, err = w.commitData(ctx, end.Lower, skip, heldBack)
	}
	if err != nil {
		return 0, false, err
	}
	switch {
	case !indexSkipped:
		w.pending = skipped
	case !heldBack:
		w.holdAll()
	}
	// Samples past the last stamp of the index stay for a later commit, even when the
	// commit skipped a channel.
	w.hasUncommittedData = partial
	if indexSkipped || len(skipped) > 0 {
		return 0, true, nil
	}
	if heldBack && !committed {
		return w.lastCommitEnd, false, nil
	}
	w.lastCommitEnd = end.Lower
	return end.Lower, false, nil
}

// commitThroughIndex commits the index of the group at end and, under the lock of its
// claim, the data channels. It returns the channels that skip held, true when skip held
// the index, and true when the commit stored samples.
func (w *idxWriter) commitThroughIndex(
	ctx context.Context,
	end telem.TimeStamp,
	skip func(ChannelKey) bool,
	heldBack bool,
) (skipped set.Set[ChannelKey], indexSkipped, committed bool, err error) {
	// The data commits run under the index claim's lock, so no holder writes the index
	// between the two. A stored index is left before skip is asked, so its data commits
	// while skip holds it.
	var left bool
	left, indexSkipped, err = w.internal[w.idx.ch.Key].CommitIndexHeldUnless(
		ctx,
		end,
		&w.group,
		skip,
		func() (err error) {
			skipped, committed, err = w.commitData(ctx, end, skip, heldBack)
			return err
		},
	)
	committed = committed || (!left && !indexSkipped)
	if err == nil && !indexSkipped {
		var undecidedCommitted bool
		skipped, undecidedCommitted, err = w.commitUndecided(
			ctx,
			end,
			skip,
			heldBack,
			skipped,
		)
		committed = committed || undecidedCommitted
	}
	return skipped, indexSkipped, committed, err
}

// commitHanded stores, in each data channel of the group, the samples that closed
// holders handed to its shared domain and that the index stamps, unless skip holds the
// channel. It commits nothing else, and returns the end of the last commit of the
// group, or true when skip held a channel with such samples.
func (w *idxWriter) commitHanded(
	ctx context.Context,
	skip func(ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	defer w.group.Publish(ctx)
	skipped := false
	for key, chW := range w.internal {
		if key == w.idx.ch.Key {
			continue
		}
		_, keySkipped, err := chW.CommitHandedUnless(ctx, &w.group, skip)
		if err != nil {
			return 0, false, err
		}
		skipped = skipped || keySkipped
	}
	if skipped {
		return 0, true, nil
	}
	return w.lastCommitEnd, false, nil
}

// holdUnstamped holds the samples of the group until the clock stamps them. It keeps
// the promise of each channel that an earlier held commit made and that no write
// changed since. It leaves a held channel whose own samples a commit already stored, as
// a prompt commit does, with no skip call. It asks skip once for each other channel,
// with no lock, and promises each channel that skip does not hold, through the samples
// that the channel holds now. It returns as with nothing to commit, or true when skip
// holds a channel.
func (w *idxWriter) holdUnstamped(
	ctx context.Context,
	skip func(ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	var refused bool
	for key, chW := range w.internal {
		if w.promised.Contains(key) {
			continue
		}
		if len(w.held) > 0 && w.held.Contains(key) {
			stored, err := w.heldStored(ctx, chW)
			if err != nil {
				return 0, false, err
			}
			if stored {
				continue
			}
		}
		if skip != nil && skip(key) {
			refused = true
			continue
		}
		if w.promised == nil {
			w.promised = make(set.Set[ChannelKey], len(w.internal))
		}
		w.promised.Add(key)
		chW.askedRef, chW.askedTo = chW.WrittenTo()
	}
	if refused {
		return 0, true, nil
	}
	return w.lastCommitEnd, false, nil
}

// commitUndecided reveals the group and commits its data channels again with end and
// onlyPending, as commitData does, when a data channel that skip does not skip is
// undecided: it holds samples that a commit of it stores and that no commit stored yet.
// A lookup sees the stamps of the index commit of the group only once the group reveals
// them. It returns the channels that the second commit skipped, or skipped when it does
// not commit again, and true when it committed a channel.
func (w *idxWriter) commitUndecided(
	ctx context.Context,
	end telem.TimeStamp,
	skip func(ChannelKey) bool,
	onlyPending bool,
	skipped set.Set[ChannelKey],
) (set.Set[ChannelKey], bool, error) {
	for key, chW := range w.internal {
		if key == w.idx.ch.Key {
			continue
		}
		undecided, err := chW.Undecided()
		if err != nil {
			return nil, false, err
		}
		if undecided && (skip == nil || !skip(key)) {
			w.group.Reveal()
			return w.commitData(ctx, end, skip, onlyPending)
		}
	}
	return skipped, false, nil
}

// heldStored reports whether a commit already stored the own samples of the held
// channel that chW writes. It reports false while the clock does not stamp them all.
func (w *idxWriter) heldStored(
	ctx context.Context,
	chW *unaryWriterState,
) (bool, error) {
	if !chW.uncommitted {
		return true, nil
	}
	ref, n := chW.WrittenTo()
	approx, ok, err := w.idx.LookupStamp(ctx, ref, n-1, index.MustBeContinuous)
	if err != nil || !ok || !approx.Exact() {
		return false, err
	}
	return chW.Stored(approx.Lower + 1)
}

// commitAsked commits each data channel of a group that does not write its index
// through the samples that its last commit asked to store, as far as the clock stamps
// them now. A held commit asks for each channel that it promises. It commits every
// channel, and returns the first error. It returns no error for the samples that the
// clock still does not stamp: the close of the channel's writer reports them.
func (w *idxWriter) commitAsked(ctx context.Context) error {
	defer w.group.Publish(ctx)
	var err error
	for _, chW := range w.internal {
		if chW.askedTo == 0 {
			continue
		}
		cErr := chW.CommitThrough(ctx, chW.askedRef, chW.askedTo, &w.group)
		if err == nil {
			err = cErr
		}
	}
	return err
}

// validateHeld returns a validation error for the first key of keys that the group does
// not write.
func (w *idxWriter) validateHeld(keys []ChannelKey) error {
	for _, key := range keys {
		if _, ok := w.internal[key]; !ok {
			return channel.Wrap(key, errors.Wrap(
				validate.ErrValidation,
				"the writer does not write the channel",
			))
		}
	}
	return nil
}

// commitHeld commits the samples of each channel of keys as CommitHeld does. A channel
// that it commits keeps no promise of a held commit, as after a commit. It commits
// every data channel, and returns the first error.
func (w *idxWriter) commitHeld(ctx context.Context, keys []ChannelKey) error {
	clock := w.idx.ch.Key
	withClock := slices.Contains(keys, clock) && w.internal[clock].Wrote()
	defer w.group.Publish(ctx)
	if withClock {
		// The clock commits through its last stamp, as Commit does, so it leaves the
		// stamps that a later commit of another holder stored.
		if _, _, err := w.internal[clock].CommitHeldUnless(
			ctx,
			w.idx.highWaterMark+1,
			&w.group,
			nil,
		); err != nil {
			return err
		}
	}
	// Close drops the uncommitted stamps of a clock that the group writes, and the
	// samples that wait for them.
	ownStamps := w.writingToIdx && !withClock
	var err error
	for _, key := range keys {
		chW := w.internal[key]
		if key == clock || !chW.Wrote() {
			continue
		}
		var cErr error
		switch {
		case ownStamps:
			// The clock does not commit here, so the channel stores only the samples
			// that the committed stamps of its clock cover.
			ref, n := chW.WrittenTo()
			cErr = chW.CommitThrough(ctx, ref, n, &w.group)
		case !w.writingToIdx && !w.unstored:
			cErr = w.commitStamped(ctx, chW)
		default:
			// A zero end commits only the samples that the clock stamps, so the channel
			// commits only once the clock stamps its last sample.
			if cErr = w.lastSampleStamped(ctx); cErr == nil {
				_, _, cErr = chW.CommitHeldUnless(ctx, 0, &w.group, nil)
			}
		}
		// Uncommitted stamps of the writer's own clock can leave samples uncommitted.
		if cErr == nil && !ownStamps {
			chW.uncommitted = false
			delete(w.promised, key)
		}
		if errors.IsAny(cErr, index.ErrDiscontinuous, domain.ErrRangeNotFound) {
			// An unstored group's samples only stream, so it has nothing to wait for.
			if w.unstored {
				cErr = nil
			} else {
				cErr = channel.Wrap(key, cErr)
			}
		}
		if err == nil {
			err = cErr
		}
		delete(w.held, key)
	}
	return err
}

// commitStamped commits the samples of chW through the last of them that the index
// stamps, in a stored group that does not write its index, and asks Close to store the
// rest that the index stamps by then. It fails as Commit does when no commit of the
// index can stamp the first of them.
func (w *idxWriter) commitStamped(ctx context.Context, chW *unaryWriterState) error {
	ref, n := chW.WrittenTo()
	if _, _, err := w.lastStamp(ctx, ref, n); err != nil {
		if err = w.unstampedYet(ctx, ref, n, err); err != nil {
			return err
		}
	}
	if err := chW.CommitThrough(ctx, ref, n, &w.group); err != nil {
		return err
	}
	chW.askedRef, chW.askedTo = ref, n
	return nil
}

// lastSampleStamped returns an error that wraps index.ErrDiscontinuous unless the clock
// stamps the last sample that an unstored group wrote, counted from its start as
// resolveCommitEnd counts it. A group that writes its index stamps its samples itself.
func (w *idxWriter) lastSampleStamped(ctx context.Context) error {
	if w.writingToIdx {
		return nil
	}
	approx, ok, err := w.idx.LookupStamp(
		ctx,
		w.start,
		w.landedCount-1,
		index.MustBeContinuous,
	)
	if err == nil && (!ok || !approx.Exact()) {
		err = index.NewDiscontinuousStampError(w.start)
	}
	return err
}

// commitData commits every data channel of the group with end, except the channels for
// which skip returns true. A held channel commits through the stamp of the last sample
// that the commit stores, after the group reveals the other channels. The channels of
// an unstored group commit after the group reveals the index. The caller publishes the
// group with no lock held. A channel that a held commit promised, with no write in it
// since, commits its promised samples without skip. With onlyPending, it commits only
// the promised and pending channels. It leaves a channel as Commit does. It returns the
// channels that it skipped, and true for committed when it committed one. It does not
// stop at an error, and returns the first error.
func (w *idxWriter) commitData(
	ctx context.Context,
	end telem.TimeStamp,
	skip func(ChannelKey) bool,
	onlyPending bool,
) (skipped set.Set[ChannelKey], committed bool, err error) {
	commit := func(
		key ChannelKey,
		chW *unaryWriterState,
		end telem.TimeStamp,
		g *domain.Group,
	) {
		chSkip := skip
		if w.promised.Contains(key) {
			chSkip = nil
		}
		left, keySkipped, cErr := chW.CommitHeldUnless(ctx, end, g, chSkip)
		if cErr == nil && !keySkipped {
			w.committedChannel(key, chW)
		}
		if keySkipped {
			if skipped == nil {
				skipped = make(set.Set[ChannelKey], 1)
			}
			skipped.Add(key)
		}
		committed = committed || cErr == nil && !left && !keySkipped
		if err == nil {
			err = cErr
		}
	}
	// An unstored channel commits the samples that the index stamps, and a lookup sees
	// the stamps of this commit only once the group reveals them.
	if w.unstored {
		w.group.Reveal()
	}
	var held []ChannelKey
	for key, chW := range w.internal {
		if key == w.idx.ch.Key ||
			(!w.promised.Contains(key) && onlyPending && !w.pending.Contains(key)) {
			continue
		}
		if len(w.held) > 0 && w.held.Contains(key) {
			if chW.uncommitted {
				held = append(held, key)
			}
			continue
		}
		commit(key, chW, end, &w.group)
	}
	if len(held) == 0 {
		return skipped, committed, err
	}
	// A zero end resolves through the stamps of this commit, which a lookup sees only
	// once the group reveals them.
	w.group.Reveal()
	for _, key := range held {
		commit(key, w.internal[key], 0, &w.group)
	}
	return skipped, committed, err
}

// committedChannel notes that the data channel key, written by chW, committed without
// a skip.
func (w *idxWriter) committedChannel(key ChannelKey, chW *unaryWriterState) {
	chW.uncommitted = false
	delete(w.promised, key)
	if !w.writingToIdx {
		chW.askedRef, chW.askedTo = chW.WrittenTo()
	}
}

// endDomain commits the group with skip, then ends the domains of its data channels and
// of its index. A held channel commits through the stamp of the last sample that the
// commit stores. Each end commits the samples of every holder that the index stamps. It
// ends nothing when a commit skips a channel, and stops at a channel that skip holds.
// It returns true when the index keeps its domain for skip.
func (w *idxWriter) endDomain(
	ctx context.Context,
	skip func(ChannelKey) bool,
) (bool, error) {
	// Ending a domain commits at once after a write that skipped a channel.
	w.writeSkipped = false
	if _, skipped, err := w.Commit(ctx, skip); err != nil || skipped {
		return skipped, err
	}
	clear(w.held)
	// The data ends run under the index claim's lock after the index commits, so each
	// finds the stamps of its samples. A data domain that outlives its index domain
	// cannot resolve its samples, so the index ends last, and only if every data domain
	// ended.
	idxW := w.internal[w.idx.ch.Key]
	// The ends wait in the group, which reports their history changes once no claim
	// lock is held, so a history handler may call the DB.
	defer w.group.Publish(ctx)
	var kept bool
	_, indexSkipped, err := idxW.CommitIndexHeldUnless(
		ctx,
		0,
		&w.group,
		skip,
		func() (err error) {
			// A data end resolves through the stamps that the index commits, which a
			// lookup sees once the group reveals them.
			w.group.Reveal()
			for key, chW := range w.internal {
				if key == w.idx.ch.Key {
					continue
				}
				if kept, err = chW.EndDomainUnless(ctx, &w.group, skip); err != nil ||
					kept {
					return err
				}
			}
			return nil
		},
	)
	if err != nil || indexSkipped || kept {
		return indexSkipped || kept, err
	}
	return idxW.EndDomainUnless(ctx, &w.group, skip)
}

func (w *idxWriter) Close(ctx context.Context) error {
	var err error
	for _, uWriter := range w.internal {
		err = errors.Join(err, uWriter.Close(ctx))
	}
	return err
}

func invalidDataTypeError(ch Channel, received telem.DataType) error {
	return channel.Wrap(ch.Key, errors.Wrapf(
		validate.ErrValidation,
		"invalid data type, expected %s, got %s",
		ch.DataType,
		received,
	))
}

func oneSeriesPerChannelError(ch Channel) error {
	return channel.Wrap(ch.Key, errors.Wrap(
		validate.ErrValidation,
		"frame must have exactly one series per channel, found more than one for "+
			"the channel",
	))
}

func sameLengthForAllSeriesError(
	ch Channel,
	lengthOfFrame int64,
	series telem.Series,
) error {
	return channel.Wrap(ch.Key, errors.Wrapf(
		validate.ErrValidation,
		"frame must have the same length for all series. The rest of the series in "+
			"the frame have length %d, while the series for the channel has length "+
			"%d. See https://docs.synnaxlabs.com/reference/client/write-data#rule-1",
		lengthOfFrame,
		series.Len(),
	))
}

// maxListedDataChannels is the most data channels that the error for a missing index
// lists.
const maxListedDataChannels = 8

// missingChannelError returns the error for a frame of the group of index, whose data
// channels are data, with no series for missing. It sorts data.
func missingChannelError(index, missing ChannelKey, data []ChannelKey) error {
	if index == missing {
		slices.Sort(data)
		shown := min(len(data), maxListedDataChannels)
		needs := make([]error, 0, shown+2)
		needs = append(needs, validate.ErrValidation)
		for _, k := range data[:shown] {
			needs = append(needs, channel.Wrap(k, errors.New("needs the index")))
		}
		if hidden := len(data) - shown; hidden > 0 {
			needs = append(needs, errors.Newf("and %d more", hidden))
		}
		return channel.Wrap(index, errors.Wrap(
			errors.Join(needs...),
			"received no data for index channel, which must be provided when "+
				"writing to its data channels",
		))
	}
	return channel.Wrap(index, errors.Wrap(
		channel.Wrap(missing, errors.Wrap(
			validate.ErrValidation,
			"frame has no series for the channel",
		)),
		"frame must have exactly one series for each data channel of the index",
	))
}

func incorrectNumberOfSeriesError(
	expected int,
	received int,
) error {
	return errors.Wrapf(
		validate.ErrValidation,
		`frame must have exactly one series for each data channel associated with an index. Expected
			%d series, got %d.
			See https://docs.synnaxlabs.com/reference/client/write-data#the-rules-of-writes
			`,
		expected,
		received,
	)
}

func (w *idxWriter) validateWrite(fr Frame) error {
	var (
		lengthOfFrame        int64 = -1
		numChannelsWrittenTo       = 0
		expectedChannels           = len(w.internal)
	)
	for rawI, k := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(rawI) {
			continue
		}
		s := fr.RawSeriesAt(rawI)
		uWriter, ok := w.internal[k]
		if !ok {
			continue
		}
		ch := uWriter.Channel
		if lengthOfFrame == -1 {
			if !ch.DataType.IsVariable() &&
				s.DataType.Density() == telem.UnknownDensity {
				return invalidDataTypeError(ch, s.DataType)
			}
			lengthOfFrame = s.Len()
		}
		if uWriter.lastWriteCall == w.numWriteCalls {
			return oneSeriesPerChannelError(ch)
		}
		uWriter.lastWriteCall = w.numWriteCalls

		if s.Len() != lengthOfFrame {
			return sameLengthForAllSeriesError(ch, lengthOfFrame, s)
		}
		numChannelsWrittenTo++
	}

	if numChannelsWrittenTo == 0 {
		return nil
	}

	if numChannelsWrittenTo != expectedChannels {
		return w.seriesCountError(fr, numChannelsWrittenTo)
	}

	return nil
}

// seriesCountError returns the error for a frame fr that holds numChannelsWrittenTo
// series for the group instead of one series per channel.
func (w *idxWriter) seriesCountError(fr Frame, numChannelsWrittenTo int) error {
	expectedChannels := len(w.internal)
	if numChannelsWrittenTo < expectedChannels {
		keys := set.New(fr.KeysSlice()...)
		for k, db := range w.internal {
			if !keys.Contains(k) {
				data := make([]ChannelKey, 0, len(w.internal)-1)
				for d := range w.internal {
					if d != w.idx.ch.Key {
						data = append(data, d)
					}
				}
				return missingChannelError(w.idx.ch.Key, db.Channel.Key, data)
			}
		}
	}
	err := incorrectNumberOfSeriesError(expectedChannels, numChannelsWrittenTo)
	zap.S().DPanic(err.Error())
	return err
}

func (w *idxWriter) validateIndexSeries(s telem.Series) error {
	if s.DataType != telem.TimestampT && s.DataType != telem.Int64T {
		return invalidDataTypeError(w.idx.ch, s.DataType)
	}
	return nil
}

// unstampedUnstored reports whether err means that the index holds no stamp for the
// last sample of an unstored group: index.ErrDiscontinuous, or domain.ErrRangeNotFound
// when that sample is the first. Such a sample only streams, so the commit ends where
// the last one ended.
func (w *idxWriter) unstampedUnstored(err error) bool {
	return w.unstored &&
		errors.IsAny(err, index.ErrDiscontinuous, domain.ErrRangeNotFound)
}

// resolveCommitEnd returns the end timestamp for a commit. For an index channel, this
// returns the high watermark. For a group that does not write its index, it returns the
// latest stamp of the last sample that each data channel stored, at the position where
// the channel stored it, or of the last sample before it that the index stamps when the
// continuous index ends before it. It records on each data channel what the index
// stamps of the samples that the channel stored, for the commit of the channel. An
// unstored group uses the last sample that a write put in the group. It returns true
// for partial when the index ends before the sample, as the commit holds the samples
// past that stamp for a later commit. A stored group returns false for stamped when the
// index stamps none of the samples of its channels yet, and a later commit of a writer
// of the index can still stamp them.
func (w *idxWriter) resolveCommitEnd(
	ctx context.Context,
) (_ index.TimeStampApproximation, partial, stamped bool, err error) {
	if w.writingToIdx {
		return index.Exactly(w.idx.highWaterMark), false, true, nil
	}
	var (
		end, ref, stamp     telem.TimeStamp
		n, count            int64
		anyStamped, waiting bool
	)
	for _, chW := range w.internal {
		chRef, chN := chW.WrittenTo()
		if chN == 0 {
			continue
		}
		if chRef != ref || chN > n {
			if stamp, count, err = w.lastStamp(ctx, chRef, chN); err != nil {
				if err = w.unstampedYet(ctx, chRef, chN, err); err != nil {
					return index.TimeStampApproximation{}, false, false, err
				}
				waiting = true
			}
			end, ref, n = max(end, stamp), chRef, chN
			anyStamped = anyStamped || count > 0
			partial = partial || count < n
		}
		chW.SetStampedTo(chRef, min(chN, count))
	}
	// An unstored channel stores no position, so an unstored group ends at the stamp of
	// the last sample that it wrote.
	if w.unstored && w.landedCount > 0 {
		if end, count, err = w.lastStamp(ctx, w.start, w.landedCount); err != nil {
			return index.TimeStampApproximation{}, false, false, err
		}
		partial = count < w.landedCount
	}
	return index.Exactly(end), partial, anyStamped || !waiting, nil
}

// lastStamp returns the stamp of the last of the n samples from the stamp ref, and n.
// When the continuous index ends before that sample, it returns the stamp of the last
// of them that the index holds, and the count of those.
func (w *idxWriter) lastStamp(
	ctx context.Context,
	ref telem.TimeStamp,
	n int64,
) (telem.TimeStamp, int64, error) {
	stamped := n
	approx, ok, err := w.idx.LookupStamp(ctx, ref, n-1, index.MustBeContinuous)
	if err == nil && !ok {
		approx, stamped, err = w.lastStamped(ctx, ref, n)
	}
	if err != nil {
		return 0, 0, err
	}
	if !approx.Exact() {
		return 0, 0, index.NewDiscontinuousStampError(ref)
	}
	return approx.Lower, stamped, nil
}

// lastStamped returns the stamp of the last of the n samples from the stamp ref that
// the continuous index holds, and the count of those. When the index holds none of
// them, it returns the error of Stamp for the last of the n samples.
func (w *idxWriter) lastStamped(
	ctx context.Context,
	ref telem.TimeStamp,
	n int64,
) (index.TimeStampApproximation, int64, error) {
	_, run, err := w.idx.Coverage(ctx, ref.Range(telem.TimeStampMax))
	if err != nil {
		return index.TimeStampApproximation{}, 0, err
	}
	if run == 0 || run > n {
		run = n
	}
	approx, err := w.idx.Stamp(ctx, ref, run-1, index.MustBeContinuous)
	if err != nil {
		return index.TimeStampApproximation{}, 0, err
	}
	return approx, run, nil
}

// unstampedYet returns nil when err, the error of lastStamp for the n samples from the
// stamp ref, means that the index stamps none of them yet in a stored group, and a
// later commit of a writer of the index can still stamp them. When no commit can stamp
// ref, it returns the error of a lookup of the last of the n samples. Otherwise it
// returns err, or the error of a failed read of the index.
func (w *idxWriter) unstampedYet(
	ctx context.Context,
	ref telem.TimeStamp,
	n int64,
	err error,
) error {
	if w.unstored ||
		!errors.IsAny(err, index.ErrDiscontinuous, domain.ErrRangeNotFound) {
		return err
	}
	final, fErr := w.startUnstampable(ctx, ref)
	switch {
	case fErr != nil:
		return fErr
	case final:
		_, err = w.stamp(ctx, ref, n-1)
		return err
	}
	return nil
}

// startUnstampable reports whether the clock holds a committed domain over ref in which
// ref is not a stamp. No later commit of the clock can stamp ref then.
func (w *idxWriter) startUnstampable(
	ctx context.Context,
	ref telem.TimeStamp,
) (bool, error) {
	approx, ok, err := w.idx.LookupStamp(ctx, ref, 0, index.MustBeContinuous)
	return ok && !approx.Exact(), err
}

// stamp returns the stamp of the sample at position i from the stamp ref, in a group
// that does not write its index.
func (w *idxWriter) stamp(
	ctx context.Context,
	ref telem.TimeStamp,
	i int64,
) (telem.TimeStamp, error) {
	approx, err := w.idx.Stamp(ctx, ref, i, index.MustBeContinuous)
	if err != nil {
		return 0, err
	}
	// An inexact approximation means ref is not an exact sample in the index, so there
	// is no defined timestamp for the samples written from it.
	if !approx.Exact() {
		return 0, index.NewDiscontinuousStampError(ref)
	}
	return approx.Lower, nil
}
