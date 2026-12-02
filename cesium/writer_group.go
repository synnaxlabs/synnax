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
	"github.com/synnaxlabs/cesium/internal/virtual"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

type unaryWriterState struct {
	unary.Writer
	lastWriteCall int
}

// idxWriter is a writer to a set of channels that all share the same index.
type idxWriter struct {
	internal map[ChannelKey]*unaryWriterState
	idx      struct {
		// Index is the index used to resolve timestamps for domains in the DB.
		*index.Domain
		// Key is the channel key of the index.
		ch channel.Channel
		// db is the unary database of the index channel. Consulted for the current
		// write cursor when this group does not write the index itself.
		db *unary.DB
		// release lets db close. A group that does not write the index retains db, so
		// that db stays open for the group's commits and persists. Nil otherwise.
		release func()
		// highWaterMark is the last timestamp written to the index. Drives commit
		// resolution (resolveCommitEnd). Only relevant when writingToIdx is true.
		highWaterMark telem.TimeStamp
	}
	// numWriteCalls tracks the number of write calls made to the idxWriter.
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
	// dataPending is true when a skipped index held back data that the writer wrote.
	// Commit commits it once the writer commits the index again, or once another holder
	// commits index stamps past the high water mark.
	dataPending bool
	// writeSkipped is true when a write skipped a channel of the group and no later
	// write landed in it. The next Commit then commits nothing.
	writeSkipped bool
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
	written   bool
	// skipped is true when the write skips the index.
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
		_, keySkipped, err := uWriter.WriteAtUnless(series, alignment, skip)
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
		series.Alignment = alignment
		if idx.written {
			series.TimeRange = idx.timeRange
		}
		fr.SetRawSeriesAt(i, series)
	}
	if skipped {
		w.holdBack(idx.skipped)
	}
	return fr, nil
}

// holdBack ends the uncommitted data of a write that skipped a channel. The data that a
// skipped index held back stays pending for a later commit.
func (w *idxWriter) holdBack(indexSkipped bool) {
	w.dataPending = w.dataPending || (indexSkipped && w.hasUncommittedData)
	w.hasUncommittedData = false
	w.writeSkipped = true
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
		w.sampleCount = int64(idx.alignment.SampleIndex()) + series.Len()
		w.landed()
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
	w.landed()
}

// landed records that a write put samples in the group.
func (w *idxWriter) landed() {
	w.hasUncommittedData = true
	w.writeSkipped = false
}

// Commit commits every channel of the group except the channels for which skip returns
// true. It returns true when it skipped a channel and the group had samples to commit.
// The first commit after a write that skipped a channel commits nothing and returns the
// end of the last commit.
func (w *idxWriter) Commit(
	ctx context.Context,
	skip func(ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	if w.writeSkipped {
		w.writeSkipped = false
		return w.lastCommitEnd, false, nil
	}
	if w.sampleCount == 0 {
		return w.lastCommitEnd, false, nil
	}
	if !w.hasUncommittedData {
		if !w.dataPending {
			return w.lastCommitEnd, false, nil
		}
		// Another holder that committed the index also committed this writer's stamps
		// in it. Otherwise this writer commits the index and the data itself.
		held, err := w.indexHoldsHighWater(ctx)
		if err != nil {
			return 0, false, err
		}
		if held {
			return w.commitPendingData(ctx, skip)
		}
	}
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
	indexSkipped := false
	if w.writingToIdx {
		idxW := w.internal[w.idx.ch.Key]
		if indexSkipped, err = idxW.CommitWithEndUnless(
			ctx,
			end.Lower,
			&w.group,
			skip,
		); err != nil {
			return 0, false, err
		}
	}
	dataSkipped := false
	if !indexSkipped {
		if dataSkipped, err = w.commitData(ctx, end.Lower, skip); err != nil {
			return 0, false, err
		}
	}
	// A skipped index holds the data back until a later commit. A skipped data channel
	// ends its uncommitted data: the writer that commits it may advance its domain past
	// this writer's high water mark.
	w.dataPending = indexSkipped
	w.hasUncommittedData = false
	if indexSkipped || dataSkipped {
		return 0, true, nil
	}
	w.lastCommitEnd = end.Lower
	return end.Lower, false, nil
}

// indexHoldsHighWater reports whether the index holds a committed stamp at the writer's
// high water mark.
func (w *idxWriter) indexHoldsHighWater(ctx context.Context) (bool, error) {
	end := w.idx.highWaterMark + 1
	covered, _, err := w.idx.Coverage(ctx, w.idx.highWaterMark.Range(end))
	return covered >= end, err
}

// commitPendingData commits the data channels that a skipped index held back. It never
// commits the index: the holder that committed it may have moved its commit end past
// this writer's. It leaves a data channel whose shared domain another holder committed
// at or past the held data, since that commit stored it.
func (w *idxWriter) commitPendingData(
	ctx context.Context,
	skip func(ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	end := w.idx.highWaterMark + 1
	defer w.group.Publish()
	var skipped, committed bool
	for key, chW := range w.internal {
		if key == w.idx.ch.Key {
			continue
		}
		stored, err := chW.CommitEnd()
		if err != nil {
			return 0, false, err
		}
		if stored >= end {
			continue
		}
		keySkipped, err := chW.CommitWithEndUnless(ctx, end, &w.group, skip)
		if err != nil {
			return 0, false, err
		}
		skipped = skipped || keySkipped
		committed = committed || !keySkipped
	}
	w.dataPending = false
	if skipped {
		return 0, true, nil
	}
	if !committed {
		return w.lastCommitEnd, false, nil
	}
	w.lastCommitEnd = end
	return end, false, nil
}

// commitData commits every data channel of the group with end, except the channels for
// which skip returns true, and returns true when it skipped one. Every channel shares
// the same end, so their errors repeat. It returns the first.
func (w *idxWriter) commitData(
	ctx context.Context,
	end telem.TimeStamp,
	skip func(ChannelKey) bool,
) (skipped bool, err error) {
	for key, chW := range w.internal {
		if key == w.idx.ch.Key {
			continue
		}
		keySkipped, cErr := chW.CommitWithEndUnless(ctx, end, &w.group, skip)
		skipped = skipped || keySkipped
		if err == nil {
			err = cErr
		}
	}
	return skipped, err
}

// endDomain commits the group with skip, then ends the domains of its data channels and
// of its index. It ends nothing when the commit skips a channel, and stops at a channel
// that skip holds. It returns true when the index keeps its domain for skip.
func (w *idxWriter) endDomain(
	ctx context.Context,
	skip func(ChannelKey) bool,
) (bool, error) {
	// Ending a domain commits at once after a write that skipped a channel.
	w.writeSkipped = false
	if _, skipped, err := w.Commit(ctx, skip); err != nil || skipped {
		return skipped, err
	}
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
	if w.idx.release != nil {
		w.idx.release()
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

// missingChannelError returns the error for a frame with no series for missing, a
// channel of the group.
func (w *idxWriter) missingChannelError(missing Channel) error {
	index := w.idx.ch
	if index.Key == missing.Key {
		data := make([]ChannelKey, 0, len(w.internal)-1)
		for k := range w.internal {
			if k != index.Key {
				data = append(data, k)
			}
		}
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
		return channel.Wrap(index.Key, errors.Wrap(
			errors.Join(needs...),
			"received no data for index channel, which must be provided when "+
				"writing to its data channels",
		))
	}
	return channel.Wrap(index.Key, errors.Wrap(
		channel.Wrap(missing.Key, errors.Wrap(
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
				return w.missingChannelError(db.Channel)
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

type virtualWriter struct {
	internal map[ChannelKey]*virtual.Writer
}

func (w virtualWriter) write(
	skip func(ChannelKey) bool,
	excluded *[]ChannelKey,
	fr Frame,
) (Frame, error) {
	for rawI, k := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(rawI) {
			continue
		}
		v, ok := w.internal[k]
		if !ok {
			continue
		}
		s := fr.RawSeriesAt(rawI)
		alignment, skipped, err := v.WriteUnless(s, skip)
		if err != nil {
			return fr, err
		}
		if skipped {
			*excluded = append(*excluded, k)
			continue
		}
		s.Alignment = alignment
		fr.SetRawSeriesAt(rawI, s)
	}
	return fr, nil
}

func (w virtualWriter) Close() error {
	var err error
	for _, chW := range w.internal {
		err = errors.Join(err, chW.Close())
	}
	return err
}
