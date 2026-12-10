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
	// pending holds each channel whose samples a skip held back. A skipped index, or a
	// write that landed in no channel, holds back every channel of the group. A later
	// Commit with no new samples commits only these channels, and leaves each one that
	// another holder's commit stored.
	pending set.Set[ChannelKey]
	// promised holds each data channel that a held commit answered commit for, until a
	// commit stores its samples.
	promised map[ChannelKey]promise
	// writeSkipped is true when a write skipped a channel of the group, landed in none,
	// and no later write landed in the group. The next Commit then commits nothing.
	writeSkipped bool
	// held maps each data channel that a write skipped, with no later write landing in
	// it, to where its own samples end. A commit commits the channel to that end, so it
	// ends before the samples that the holder of the skip writes.
	held map[ChannelKey]heldSamples
	// lastCommitEnd stores the end timestamp from the last successful commit,
	// returned when Commit is called with no new data to commit.
	lastCommitEnd telem.TimeStamp
	// group shows every channel of a commit to readers in one step.
	group domain.Group
}

// promise is the answer of a held commit to commit the samples of a data channel.
type promise struct {
	// start is the start of the held commit.
	start telem.TimeStamp
	// count is the number of the samples of the channel that the promise covers. They
	// commit through the stamp of sample count-1.
	count int64
	// changed is true when a write landed in the channel after the held commit. The
	// samples then commit only under the answer of a later commit.
	changed bool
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
	// A data channel that this write skips holds samples through the last write that
	// landed in the group, or none past the last commit when no write landed. A group
	// that does not write the index finds their end through the index at a commit.
	held := heldSamples{end: w.lastCommitEnd}
	switch {
	case !w.writingToIdx:
		held.count = w.sampleCount
	case w.sampleCount > 0:
		held.end = w.idx.highWaterMark + 1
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
			w.hold(key, held)
			continue
		}
		if !incrementedSampleCount {
			w.countSamples(alignment, series.Len())
			incrementedSampleCount = true
		}
		w.landed(key)
		landed = true
		series.Alignment = alignment
		if idx.written {
			series.TimeRange = idx.timeRange
		}
		fr.SetRawSeriesAt(i, series)
	}
	if skipped && !landed {
		w.holdBack()
	}
	return fr, nil
}

// holdBack holds back the uncommitted data of a write that skipped a channel and landed
// in none for a later commit.
func (w *idxWriter) holdBack() {
	if w.hasUncommittedData {
		w.holdAll()
	}
	w.hasUncommittedData = false
	w.writeSkipped = true
}

// heldSamples locates the end of the own samples of a held channel. While count is not
// zero and found is false, the end is past the stamp of the last of the first count
// samples of a group that does not write the index. Otherwise it is end.
type heldSamples struct {
	end   telem.TimeStamp
	count int64
	found bool
}

// hold records that a write skipped the data channel key, whose own samples end where
// samples says. It keeps the record of a channel that an earlier write held.
func (w *idxWriter) hold(key ChannelKey, samples heldSamples) {
	if w.held == nil {
		w.held = make(map[ChannelKey]heldSamples, 1)
	}
	if _, ok := w.held[key]; !ok {
		w.held[key] = samples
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
	if p, ok := w.promised[key]; ok {
		p.changed = true
		w.promised[key] = p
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
// channel held back, and a commit of a group whose clock has not committed the stamps
// of its samples yet. A data channel that a write skipped commits through the stamp of
// its own last sample until a later write lands in it. A channel that a held commit
// promised commits its promised samples until a write lands in it, as a prompt commit
// would have committed them. A later commit asks skip for each other channel.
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
	end, stamped, err := w.resolveCommitEnd(ctx, w.sampleCount)
	if err != nil {
		return 0, false, err
	}
	if !stamped {
		return w.holdUnstamped(ctx, skip)
	}
	// because the range is exclusive, we need to add 1 nanosecond to the end
	end.Lower++
	indexSkipped, skipped, committed, err := w.commitGroup(
		ctx,
		end.Lower,
		skip,
		heldBack,
	)
	if err != nil {
		return 0, false, err
	}
	if !indexSkipped && len(w.held) > 0 {
		var heldCommitted bool
		skipped, heldCommitted, err = w.commitHeld(ctx, skip, heldBack, skipped)
		if err != nil {
			return 0, false, err
		}
		committed = committed || heldCommitted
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

// holdUnstamped holds the samples of the group until the clock stamps them. It keeps
// the promise of each channel that an earlier held commit made and that no write
// changed since. It leaves a held channel whose own samples a commit already stored, as
// commitHeld does, with no skip call. It asks skip once for each other channel, with no
// lock, and promises each channel that skip does not hold, a held channel through its
// own last sample. It returns as with nothing to commit, or true when skip holds a
// channel.
func (w *idxWriter) holdUnstamped(
	ctx context.Context,
	skip func(ChannelKey) bool,
) (telem.TimeStamp, bool, error) {
	var refused bool
	for key, chW := range w.internal {
		if p, ok := w.promised[key]; ok && !p.changed {
			continue
		}
		count := w.sampleCount
		if samples, held := w.held[key]; held {
			stored, err := w.heldStored(ctx, key, chW)
			if err != nil {
				return 0, false, err
			}
			if stored {
				continue
			}
			count = samples.count
		}
		if skip != nil && skip(key) {
			refused = true
			continue
		}
		if w.promised == nil {
			w.promised = make(map[ChannelKey]promise, len(w.internal))
		}
		w.promised[key] = promise{start: w.lastCommitEnd, count: count}
	}
	if refused {
		return 0, true, nil
	}
	return w.lastCommitEnd, false, nil
}

// commitUnstamped commits the samples of each channel that a held commit promised and
// that no commit stored since. It returns an error that wraps index.ErrDiscontinuous
// and names the start of the earliest of those held commits when the clock still does
// not stamp them all, or when a write landed in one of those channels after its held
// commit.
func (w *idxWriter) commitUnstamped(ctx context.Context) error {
	var (
		count   int64
		changed bool
		start   = telem.TimeStampMax
	)
	for _, p := range w.promised {
		start = min(start, p.start)
		count = max(count, p.count)
		changed = changed || p.changed
	}
	if changed {
		return unstampedError(start)
	}
	end, stamped, err := w.resolveCommitEnd(ctx, count)
	if err != nil {
		return err
	}
	if !stamped {
		return unstampedError(start)
	}
	defer w.group.Publish()
	for key, p := range w.promised {
		if _, pErr := w.commitPromised(ctx, key, p, end.Lower+1, count); err == nil {
			err = pErr
		}
	}
	return err
}

// commitPromised commits the samples of the data channel key that a held commit
// promised, under no skip, through the stamp of the last of them. end is the end of a
// commit of count samples of the group. It returns true when it committed them.
func (w *idxWriter) commitPromised(
	ctx context.Context,
	key ChannelKey,
	p promise,
	end telem.TimeStamp,
	count int64,
) (bool, error) {
	if p.count != count {
		approx, stamped, err := w.resolveCommitEnd(ctx, p.count)
		if err != nil {
			return false, err
		}
		if !stamped {
			return false, unstampedError(p.start)
		}
		end = approx.Lower + 1
	}
	left, _, err := w.internal[key].CommitHeldUnless(ctx, end, &w.group, nil)
	if err != nil {
		return false, err
	}
	delete(w.promised, key)
	return !left, nil
}

// commitGroup commits the index and every data channel of the group that no write holds
// with end, then publishes the commit. It returns true for indexSkipped when skip holds
// the index, the channels that it skipped, and true for committed when it committed
// one.
func (w *idxWriter) commitGroup(
	ctx context.Context,
	end telem.TimeStamp,
	skip func(ChannelKey) bool,
	onlyPending bool,
) (indexSkipped bool, skipped set.Set[ChannelKey], committed bool, err error) {
	// No reader sees a channel of the commit before every channel has committed, so no
	// read finds an index sample without its data.
	defer w.group.Publish()
	if !w.writingToIdx {
		skipped, committed, err = w.commitData(ctx, end, skip, onlyPending)
		return false, skipped, committed, err
	}
	// The index persists first: after a restart, a reader resolves a data domain
	// through the index. A skipped index leaves its data channels with no stamps of
	// this writer, so the group waits. The data commits run under the index claim's
	// lock, so no holder writes the index between the two. A stored index is left
	// before skip is asked, so its data commits while skip holds it.
	left, indexSkipped, err := w.internal[w.idx.ch.Key].CommitIndexHeldUnless(
		ctx,
		end,
		&w.group,
		skip,
		func() (err error) {
			skipped, committed, err = w.commitData(ctx, end, skip, onlyPending)
			return err
		},
	)
	return indexSkipped, skipped, committed || (!left && !indexSkipped), err
}

// commitData commits every data channel of the group with end, except the held channels
// and the channels for which skip returns true. A channel that a held commit promised,
// with no write in it since, commits its promised samples without skip. With
// onlyPending, it commits only the promised and pending channels. It leaves a channel
// as Commit does. It returns the channels that it skipped, and true for committed when
// it committed one. It does not stop at an error, and returns the first error.
func (w *idxWriter) commitData(
	ctx context.Context,
	end telem.TimeStamp,
	skip func(ChannelKey) bool,
	onlyPending bool,
) (skipped set.Set[ChannelKey], committed bool, err error) {
	for key, chW := range w.internal {
		if key == w.idx.ch.Key {
			continue
		}
		if p, ok := w.promised[key]; ok && !p.changed {
			kept, pErr := w.commitPromised(ctx, key, p, end, w.sampleCount)
			committed = committed || kept
			if err == nil {
				err = pErr
			}
			continue
		}
		if _, held := w.held[key]; held || (onlyPending && !w.pending.Contains(key)) {
			continue
		}
		left, keySkipped, cErr := chW.CommitHeldUnless(ctx, end, &w.group, skip)
		if keySkipped {
			if skipped == nil {
				skipped = make(set.Set[ChannelKey], 1)
			}
			skipped.Add(key)
		}
		committed = committed || cErr == nil && !left && !keySkipped
		if cErr == nil && !keySkipped {
			delete(w.promised, key)
		}
		if err == nil {
			err = cErr
		}
	}
	return skipped, committed, err
}

// commitHeld commits each held channel through the end of its own samples. It runs
// after the group publishes, so the commit ends past the stamps of the samples that
// another writer added to the channel. Readers can see the stamps of the group before
// the samples of a held channel. With onlyPending, it commits only the pending
// channels. It leaves a held channel with no samples past the last commit of the
// writer, and does not ask skip for it. It adds each channel that it skipped to
// skipped, and returns it with true for committed when it committed one. It does not
// stop at an error, and returns the first error.
func (w *idxWriter) commitHeld(
	ctx context.Context,
	skip func(ChannelKey) bool,
	onlyPending bool,
	skipped set.Set[ChannelKey],
) (_ set.Set[ChannelKey], committed bool, err error) {
	for key := range w.held {
		if onlyPending && !w.pending.Contains(key) {
			continue
		}
		end, stamped, cErr := w.heldEnd(ctx, key)
		if cErr == nil && !stamped {
			cErr = index.NewDiscontinuousStampError(w.start)
		}
		var left, keySkipped bool
		switch {
		case cErr != nil:
		case end <= w.lastCommitEnd:
			left = true
		default:
			left, keySkipped, cErr = w.internal[key].CommitHeldUnless(
				ctx,
				end,
				nil,
				skip,
			)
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

// heldStored reports whether a commit already stored the own samples of the held
// channel key, which chW writes. It reports false while the clock does not stamp them.
func (w *idxWriter) heldStored(
	ctx context.Context,
	key ChannelKey,
	chW *unaryWriterState,
) (bool, error) {
	end, stamped, err := w.heldEnd(ctx, key)
	if err != nil || !stamped {
		return false, err
	}
	if end <= w.lastCommitEnd {
		return true, nil
	}
	return chW.Stored(end)
}

// heldEnd returns the end of the own samples of the held channel key, and false when
// the clock does not stamp them yet. It keeps an end that it finds through the index,
// and the count that a held commit promises.
func (w *idxWriter) heldEnd(
	ctx context.Context,
	key ChannelKey,
) (telem.TimeStamp, bool, error) {
	samples := w.held[key]
	if samples.count == 0 || samples.found {
		return samples.end, true, nil
	}
	approx, stamped, err := w.resolveCommitEnd(ctx, samples.count)
	if err != nil || !stamped {
		return 0, false, err
	}
	samples.end, samples.found = approx.Lower+1, true
	w.held[key] = samples
	return samples.end, true, nil
}

// endDomain commits the group with skip, then ends the domains of its data channels and
// of its index. A held channel commits through the end of its own samples. It ends
// nothing when a commit skips a channel, and stops at a channel that skip holds. It
// returns true when the index keeps its domain for skip.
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
// returns the high watermark. For a non-index channel, this returns the stamp of sample
// count-1 of the group. It returns false when the clock has not committed that stamp
// yet, and a later commit of a writer of the clock can still stamp it.
func (w *idxWriter) resolveCommitEnd(
	ctx context.Context,
	count int64,
) (index.TimeStampApproximation, bool, error) {
	if w.writingToIdx {
		return index.Exactly(w.idx.highWaterMark), true, nil
	}
	approx, err := w.idx.Stamp(ctx, w.start, count-1, index.MustBeContinuous)
	if errors.IsAny(err, index.ErrDiscontinuous, domain.ErrRangeNotFound) {
		final, fErr := w.startUnstampable(ctx)
		if fErr != nil || !final {
			return approx, false, fErr
		}
	}
	if err != nil {
		return approx, false, err
	}
	// An inexact approximation means w.start is not an exact sample in the index, so
	// there is no defined timestamp for the samples written by this writer. Committing
	// anyway would use the approximation's zero-valued lower bound as the commit end.
	if !approx.Exact() {
		return approx, false, index.NewDiscontinuousStampError(w.start)
	}
	return approx, true, nil
}

// startUnstampable reports whether the clock holds a committed domain over the start of
// the group in which the start is not a stamp. No later commit of the clock can stamp
// the start then.
func (w *idxWriter) startUnstampable(ctx context.Context) (bool, error) {
	approx, err := w.idx.Stamp(ctx, w.start, 0, index.MustBeContinuous)
	if errors.Is(err, domain.ErrRangeNotFound) {
		return false, nil
	}
	return err == nil && !approx.Exact(), err
}

// unstampedError is the error of a Close that could not finish the held commit of the
// samples written from start.
func unstampedError(start telem.TimeStamp) error {
	return errors.Wrapf(
		index.ErrDiscontinuous,
		"the commit of every sample written from %s waited for index stamps, "+
			"and Close could not finish it",
		start,
	)
}
