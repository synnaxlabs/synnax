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
	// end is the exclusive end of the index series of the last write that landed in the
	// channel, or zero when the group does not write its index.
	end telem.TimeStamp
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
	start       telem.TimeStamp
	// anchor is the index write cursor observed at this group's first write, valid only
	// when writingToIdx is false. Every subsequent write is stamped at anchor plus the
	// number of samples the group has already written, so a group that does not write
	// the index still lands in the index's sample space.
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
	// pending holds each channel whose samples a skip held back. A skipped index holds
	// back every channel of the group. A write that skips a channel and lands in none,
	// while a skip holds samples back, holds back each channel that it did not skip. A
	// later Commit with no new samples commits only these channels, and leaves each one
	// that a commit stored.
	pending set.Set[ChannelKey]
	// writeSkipped is true when a write skipped a channel of the group, landed in none,
	// and no later write landed in the group. The next Commit then commits nothing.
	writeSkipped bool
	// held holds the data channels that a write skipped while it landed in another
	// channel of the group, with no later write landing in them. Commit leaves their
	// samples, and skips one that skip holds only while it has uncommitted samples.
	// endDomain commits them through the stamp of their own last sample.
	held set.Set[ChannelKey]
	// lastCommitEnd stores the end timestamp from the last successful commit,
	// returned when Commit is called with no new data to commit.
	lastCommitEnd telem.TimeStamp
	// group shows every channel of a commit to readers in one step.
	group domain.Group
}

// resolveAlignment returns the alignment for the current write when no index series is
// available to establish it. A group that writes the index takes the index's cursor
// directly. A group that does not anchors on the cursor covering its start timestamp,
// resolved once, and offsets by the number of samples it has written since, so the
// index is consulted once per writer rather than once per write.
func (w *idxWriter) resolveAlignment() (telem.Alignment, error) {
	if w.writingToIdx {
		return w.idx.db.WriteCursor(w.start)
	}
	if !w.anchorSet {
		anchor, err := w.idx.db.WriteCursor(w.start)
		if err != nil {
			return 0, err
		}
		w.anchor = anchor
		w.anchorSet = true
	}
	return w.anchor.AddSamples(uint32(w.sampleCount)), nil
}

// indexWrite is what writing the index series of a frame establishes for the data
// series of the frame.
type indexWrite struct {
	alignment telem.Alignment
	timeRange telem.TimeRange
	// last is the last stamp of the index series, or zero when the group did not write
	// it.
	last    telem.TimeStamp
	written bool
	skipped bool
}

func (w *idxWriter) write(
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
	idx, err := w.writeIndex(skip, excluded, fr)
	if err != nil {
		return fr, err
	}
	var (
		skipped                = idx.skipped
		landed                 = idx.written
		alignment              = idx.alignment
		alignmentSet           = idx.written
		incrementedSampleCount = idx.written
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
		if idx.written {
			uWriter.SetDomainStart(idx.timeRange.Start)
		}
		_, keySkipped, err := uWriter.WriteAtUnless(series, alignment, idx.last, skip)
		if err != nil {
			return fr, err
		}
		if keySkipped {
			*excluded = append(*excluded, key)
			skipped = true
			continue
		}
		if !incrementedSampleCount {
			w.countSamples(alignment, series.Len())
			incrementedSampleCount = true
		}
		w.landed(key)
		landed = true
		uWriter.uncommitted, uWriter.end = true, idx.timeRange.End
		series.Alignment = alignment
		if idx.written {
			series.TimeRange = idx.timeRange
		}
		fr.SetRawSeriesAt(i, series)
	}
	switch {
	case skipped && !landed:
		w.holdBack(idx.skipped, *excluded)
	case skipped:
		w.hold(*excluded)
	}
	return fr, nil
}

// holdBack ends the uncommitted data of a write that skipped a channel and landed in
// none. The data that a skipped index held back stays pending for a later commit. While
// a skip holds samples back, a commit of them also commits the index past this write,
// so each channel that this write did not skip becomes pending too. A channel that it
// skipped stops being pending, because a commit would store its samples with an end
// past their own stamps.
func (w *idxWriter) holdBack(indexSkipped bool, excluded []ChannelKey) {
	switch {
	case indexSkipped:
		if w.hasUncommittedData {
			w.holdAll()
		}
	case len(w.pending) > 0:
		for key := range w.internal {
			if slices.Contains(excluded, key) {
				w.pending.Remove(key)
			} else {
				w.pending.Add(key)
			}
		}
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
		if idx.alignment, idx.skipped, err = uWriter.WriteUnless(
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
		idx.last = w.idx.highWaterMark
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

// countSamples records the n samples of the first data series a write stamps with
// alignment. A data channel's alignment is expressed in its index's sample space, so it
// does not report a position measured from this writer's start. resolveCommitEnd needs
// that measurement, so the group counts its own.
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
}

// Commit commits every channel of the group except the channels for which skip returns
// true. It leaves a channel, and does not call skip for it, when a commit after the
// last write to the channel stored its samples through the end of the commit. It
// returns true when it skipped a channel and the group had samples to commit. A later
// commit stores the samples of a skipped channel. With no new samples, it commits only
// the channels whose samples a skip held back. The first commit after a write that
// skipped a channel and landed in none commits nothing and returns the end of the last
// commit. So does a commit that leaves every channel of the samples that a skipped
// channel held back. After a write that skipped a data channel and landed in another,
// each commit leaves the samples of the skipped channel until a later write lands in
// it.
func (w *idxWriter) Commit(
	ctx context.Context,
	skip func(ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	if w.writeSkipped {
		w.writeSkipped = false
		return w.lastCommitEnd, false, nil
	}
	if w.sampleCount == 0 || (!w.hasUncommittedData && len(w.pending) == 0) {
		return w.lastCommitEnd, false, nil
	}
	heldBack := !w.hasUncommittedData
	end, err := w.resolveCommitEnd(ctx)
	if err != nil {
		return 0, false, err
	}
	// because the range is exclusive, we need to add 1 nanosecond to the end
	end.Lower++
	// No reader sees a channel of the commit before every channel has committed, so no
	// read finds an index sample without its data.
	defer w.group.Publish()
	// The index persists first: after a restart, a reader resolves a data domain
	// through the index. A skipped index leaves its data channels with no stamps of
	// this writer, so the group waits.
	var (
		indexSkipped, committed bool
		skipped                 set.Set[ChannelKey]
	)
	if w.writingToIdx {
		// The data commits run under the index claim's lock, so no holder writes the
		// index between the two. A stored index is left before skip is asked, so its
		// data commits while skip holds it.
		var left bool
		left, indexSkipped, err = w.internal[w.idx.ch.Key].CommitIndexHeldUnless(
			ctx,
			end.Lower,
			&w.group,
			skip,
			func() (err error) {
				skipped, committed, err = w.commitData(ctx, end.Lower, skip, heldBack)
				return err
			},
		)
		committed = committed || (!left && !indexSkipped)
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
	w.hasUncommittedData = false
	if indexSkipped || len(skipped) > 0 {
		return 0, true, nil
	}
	if heldBack && !committed {
		return w.lastCommitEnd, false, nil
	}
	w.lastCommitEnd = end.Lower
	return end.Lower, false, nil
}

// commitData commits every data channel of the group with end, except the held channels
// and the channels for which skip returns true. With onlyPending, it commits only the
// pending channels. It leaves a channel as Commit does. It returns the channels that it
// skipped and the held channels with uncommitted samples that skip holds and that no
// commit of another holder stored, and true for committed when it committed one. It
// does not stop at an error, and returns the first error.
func (w *idxWriter) commitData(
	ctx context.Context,
	end telem.TimeStamp,
	skip func(ChannelKey) bool,
	onlyPending bool,
) (skipped set.Set[ChannelKey], committed bool, err error) {
	for key, chW := range w.internal {
		if key == w.idx.ch.Key || (onlyPending && !w.pending.Contains(key)) {
			continue
		}
		var (
			left, keySkipped bool
			cErr             error
		)
		if len(w.held) > 0 && w.held.Contains(key) {
			left, keySkipped, cErr = leaveHeld(ctx, chW, skip)
		} else {
			left, keySkipped, cErr = chW.CommitHeldUnless(ctx, end, &w.group, skip)
			if cErr == nil && !keySkipped {
				chW.uncommitted = false
			}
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
	return skipped, committed, err
}

// leaveHeld leaves the uncommitted samples of the held channel of chW. It skips the
// channel when skip holds it, unless a commit of another holder stored the samples.
func leaveHeld(
	ctx context.Context,
	chW *unaryWriterState,
	skip func(ChannelKey) bool,
) (left, skipped bool, err error) {
	if !chW.uncommitted || skip == nil {
		return true, false, nil
	}
	// The skip given to CommitHeldUnless always holds, so it commits nothing. It runs
	// only when no commit stored the samples.
	_, _, err = chW.CommitHeldUnless(ctx, chW.end, nil, func(key ChannelKey) bool {
		skipped = skip(key)
		return true
	})
	return true, skipped, err
}

// endDomain commits the group with skip, then ends the domains of its data channels and
// of its index. A held channel commits through the stamp of its own last sample. It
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
	for key := range w.held {
		chW := w.internal[key]
		if !chW.uncommitted {
			continue
		}
		_, skipped, err := chW.CommitHeldUnless(ctx, chW.end, nil, skip)
		if err != nil || skipped {
			return skipped, err
		}
		chW.uncommitted = false
	}
	clear(w.held)
	// A data domain that outlives its index domain cannot resolve its samples, so the
	// index ends last, and only if every data domain ended.
	for key, chW := range w.internal {
		if key == w.idx.ch.Key {
			continue
		}
		if kept, err := chW.EndDomainUnless(ctx, skip); err != nil || kept {
			return kept, err
		}
	}
	return w.internal[w.idx.ch.Key].EndDomainUnless(ctx, skip)
}

func (w *idxWriter) Close() error {
	var err error
	for _, uWriter := range w.internal {
		err = errors.Join(err, uWriter.Close())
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

// resolveCommitEnd returns the end timestamp for a commit. For an index channel, this
// returns the high watermark. For a non-index channel, this returns a stamp to the
// approximation of the end.
func (w *idxWriter) resolveCommitEnd(
	ctx context.Context,
) (index.TimeStampApproximation, error) {
	if w.writingToIdx {
		return index.Exactly(w.idx.highWaterMark), nil
	}
	approx, err := w.idx.Stamp(ctx, w.start, w.sampleCount-1, index.MustBeContinuous)
	if err != nil {
		return approx, err
	}
	// An inexact approximation means w.start is not an exact sample in the index, so
	// there is no defined timestamp for the samples written by this writer. Committing
	// anyway would use the approximation's zero-valued lower bound as the commit end.
	if !approx.Exact() {
		return approx, index.NewDiscontinuousStampError(w.start)
	}
	return approx, nil
}
