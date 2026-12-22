// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// rateSamples is how many of the newest stored samples of an input rate it: the median
// of their 16 intervals.
const rateSamples = 17

// LastSample returns the last stored sample of ch before end, whatever its age, with
// its stamp: the sample that a join holds for ch at its first stamp. The sample has the
// data type of ch, also when it is from before a change of it. It returns empty series
// when ch has no sample before end, or when the sample does not convert to that type. A
// virtual channel stores none.
func LastSample(
	ctx context.Context,
	frm *framer.Service,
	ch channel.Channel,
	end telem.TimeStamp,
) (data, time telem.Series, err error) {
	return storedSamples(ctx, frm, ch, end, end, 1)
}

const (
	// loadChunk is how many samples SamplesFrom reads at once. It reads those of a
	// variable type one at a time, since each can be large.
	loadChunk = 1 << 10
	// mostSamples and mostBytes are what a live join keeps of an input, so SamplesFrom
	// reads no further back.
	mostSamples = 1 << 16
	mostBytes   = 64 << 20
)

// SamplesFrom returns the newest stored sample of ch at or before at and each later
// one, with their stamps: what a live join whose first stamp is at can need from the
// store. It can also return samples from before those. The samples have the data type
// of ch, and it returns only those after the last segment that does not convert to it.
// It reads back from the newest sample, and stops after 65,536 samples or 64 MiB. A
// virtual channel stores none.
func SamplesFrom(
	ctx context.Context,
	frm *framer.Service,
	ch channel.Channel,
	at telem.TimeStamp,
) (data, time telem.Series, err error) {
	chunk := int64(loadChunk)
	if ch.DataType.IsVariable() {
		chunk = 1
	}
	return storedSamples(ctx, frm, ch, at, telem.TimeStampMax, chunk)
}

// storedSamples returns what SamplesFrom does, of the samples before end. It reads
// chunk samples at a time.
func storedSamples(
	ctx context.Context,
	frm *framer.Service,
	ch channel.Channel,
	at, end telem.TimeStamp,
	chunk int64,
) (data, time telem.Series, err error) {
	if ch.Virtual {
		return data, time, nil
	}
	it, err := frm.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      channel.Keys{ch.Key()},
		Bounds:    telem.TimeRange{Start: telem.TimeStampMin, End: end},
		ChunkSize: chunk,
	})
	if err != nil {
		return data, time, err
	}
	var (
		samples, stamps telem.MultiSeries
		count           int64
		size            telem.Size
	)
	// The loop appends the newest series first, so that each step costs only its own
	// samples.
	for ok := it.SeekLast() && it.Prev(framer.IteratorAutoSpan); ok; {
		fr := it.Value()
		read, times := fr.Get(ch.Key()), stampsOf(fr, ch)
		slices.Reverse(read.Series)
		samples.Series = append(samples.Series, read.Series...)
		count, size = count+read.Len(), size+sizeOf(read)
		reached := reaches(times, at)
		slices.Reverse(times)
		stamps.Series = append(stamps.Series, times...)
		ok = !reached && count < mostSamples && size < mostBytes &&
			it.Prev(framer.IteratorAutoSpan)
	}
	slices.Reverse(samples.Series)
	slices.Reverse(stamps.Series)
	if err = errors.Combine(it.Error(), it.Close()); err != nil {
		return data, time, err
	}
	time = flatten(stamps)
	newest, _, ok := lo.FindLastIndexOf(
		samples.Series,
		func(s telem.Series) bool { return s.Len() > 0 },
	)
	if !ok || time.Len() == 0 {
		return telem.Series{}, telem.Series{}, nil
	}
	// With no later sample, the last one is the only one to hold. It converts alone, so
	// an older one that the data type of ch does not hold cannot drop it.
	if time.ValueAt[telem.TimeStamp](-1) <= at {
		samples.Series = []telem.Series{newest.Last()}
	}
	data = flatten(newestOf(samples, ch.DataType))
	return data, lastOf(time, data.Len()), nil
}

func sizeOf(m telem.MultiSeries) telem.Size {
	return lo.SumBy(m.Series, func(s telem.Series) telem.Size { return s.Size() })
}

// reaches returns true when stamps, which rise, hold one at or before at.
func reaches(stamps []telem.Series, at telem.TimeStamp) bool {
	for _, s := range stamps {
		if s.Len() > 0 {
			return s.ValueAt[telem.TimeStamp](0) <= at
		}
	}
	return false
}

// newestOf returns the series of m after the last one that does not convert to dt,
// converted to dt: a read gives each segment in its stored type, and a join takes one
// type.
func newestOf(m telem.MultiSeries, dt telem.DataType) telem.MultiSeries {
	first := len(m.Series)
	for ; first > 0; first-- {
		converted, err := telem.Convert(m.Series[first-1], dt)
		if err != nil {
			break
		}
		m.Series[first-1] = converted
	}
	m.Series = m.Series[first:]
	return m
}

// lastOf returns the last n samples of s, a series of stamps, or s when it holds no
// more than n.
func lastOf(s telem.Series, n int64) telem.Series {
	drop := s.Len() - n
	if drop <= 0 {
		return s
	}
	s.Data = s.Data[drop*int64(telem.TimestampT.Density()):]
	s.Alignment = s.Alignment.AddSamples(uint32(drop) * s.Multiple())
	return s
}

// FirstStamp returns the stamp at which the stored samples of ch start, or
// telem.TimeStampMax when ch stores none. A virtual channel stores none.
func FirstStamp(
	ctx context.Context,
	frm *framer.Service,
	ch channel.Channel,
) (telem.TimeStamp, error) {
	if ch.Virtual {
		return telem.TimeStampMax, nil
	}
	it, err := frm.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      channel.Keys{ch.Key()},
		Bounds:    telem.TimeRangeMax,
		ChunkSize: 1,
	})
	if err != nil {
		return 0, err
	}
	first := telem.TimeStampMax
	if it.SeekFirst() && it.Next(framer.IteratorAutoSpan) {
		for _, s := range it.Value().Get(ch.Key()).Series {
			if s.Len() > 0 {
				first = min(first, s.TimeRange.Start)
			}
		}
	}
	return first, errors.Combine(it.Error(), it.Close())
}

// flatten returns the samples of m in one series, with the alignment of its first.
func flatten(m telem.MultiSeries) telem.Series {
	if len(m.Series) == 0 {
		return telem.Series{}
	}
	s := m.Series[0]
	if len(m.Series) > 1 {
		s.Data, s.TimeRange = m.Data(), m.TimeRange()
	}
	return s
}

// lastSamples returns the last n stored samples of each of keys before end, or fewer
// when fewer exist. Each series of a data channel comes with the stamps of its index
// for the same alignments, unless keys holds the index.
func lastSamples(
	ctx context.Context,
	frm *framer.Service,
	keys channel.Keys,
	end telem.TimeStamp,
	n int64,
) (framer.Frame, error) {
	it, err := frm.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      keys,
		Bounds:    telem.TimeRange{Start: telem.TimeStampMin, End: end},
		ChunkSize: n,
	})
	if err != nil {
		return framer.Frame{}, err
	}
	var fr framer.Frame
	if it.SeekLast() && it.Prev(framer.IteratorAutoSpan) {
		fr = it.Value()
	}
	if err = errors.Combine(it.Error(), it.Close()); err != nil {
		return framer.Frame{}, err
	}
	return fr, nil
}

// medianInterval returns the median interval between the stamps of series, a read of an
// index, or of the clocks of a channel with no index, in the stretch of its newest
// sample: the samples on the clock of the newest stamp whose alignments share the
// domain of the newest sample there. It returns false when the stretch holds fewer than
// 2 samples.
func medianInterval(series []telem.Series) (telem.TimeSpan, bool) {
	var (
		newest telem.Alignment
		last   telem.TimeStamp
		clock  uint32
		found  bool
	)
	// Alignments on two clocks do not compare, so the stamps pick the clock.
	for _, s := range series {
		if s.Len() == 0 {
			continue
		}
		if at := s.ValueAt[telem.TimeStamp](-1); !found || at > last {
			last, clock, found = at, s.Clock, true
		}
	}
	if !found {
		return 0, false
	}
	for _, s := range series {
		if s.Len() > 0 && s.Clock == clock {
			newest = max(newest, s.AlignmentBounds().Upper-1)
		}
	}
	var stamps []telem.TimeStamp
	for _, s := range series {
		if s.Clock != clock {
			continue
		}
		for i := range int(s.Len()) {
			if s.Alignment.AddSamples(uint32(i)).DomainIndex() == newest.DomainIndex() {
				stamps = append(stamps, s.ValueAt[telem.TimeStamp](i))
			}
		}
	}
	if len(stamps) < 2 {
		return 0, false
	}
	intervals := make([]telem.TimeSpan, len(stamps)-1)
	for i := range intervals {
		intervals[i] = telem.TimeSpan(stamps[i+1] - stamps[i])
	}
	slices.Sort(intervals)
	n := len(intervals)
	low, high := intervals[(n-1)/2], intervals[n/2]
	return low + (high-low)/2, true
}

// timeKey returns the key whose read gives the stamps of ch, a stored channel: its
// index, or ch itself when it has none.
func timeKey(ch channel.Channel) channel.Key {
	if idx := ch.Index(); idx != 0 {
		return idx
	}
	return ch.Key()
}

// stampsOf returns the stamps of ch, a stored channel, in fr, a read of timeKey(ch).
// The clocks of its segments give the stamps of a channel with no index.
func stampsOf(fr framer.Frame, ch channel.Channel) []telem.Series {
	if ch.Index() == 0 {
		return fr.TimeOf(ch.Key()).Series
	}
	return fr.Get(ch.Index()).Series
}

// pick returns the primary of a calculation whose reads, in the order of their first
// use in its text, are inputs: the input with the smallest median interval in its
// newest stored stretch, the first on a tie. When no input has stored data, it is the
// first input that is not virtual, or else the first with a clock, or else the first.
// clocks holds the clocks that Clocks returns for inputs. It returns nil for no inputs.
// An input whose read finds no stored channel has no stored data, and so does one whose
// read fails for another reason, which pick gives to the error handler. It returns the
// error of ctx when a read fails after ctx ends.
func (s *Service) pick(
	ctx context.Context,
	inputs []channel.Channel,
	clocks map[channel.Key]channel.Key,
) (*channel.Key, error) {
	var (
		best     *channel.Key
		bestSpan telem.TimeSpan
	)
	for _, in := range inputs {
		if in.Virtual {
			continue
		}
		fr, err := lastSamples(
			ctx,
			s.framer,
			channel.Keys{timeKey(in)},
			telem.TimeStampMax,
			rateSamples,
		)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			if !errors.Is(err, query.ErrNotFound) {
				s.handleError(errors.Wrapf(
					err,
					"failed to read the timestamps of channel %s to pick the primary "+
						"input of a calculation",
					in.Name,
				))
			}
			continue
		}
		span, ok := medianInterval(stampsOf(fr, in))
		if ok && (best == nil || span < bestSpan) {
			best, bestSpan = new(in.Key()), span
		}
	}
	if best != nil {
		return best, nil
	}
	if in, ok := lo.Find(inputs, func(ch channel.Channel) bool {
		return !ch.Virtual
	}); ok {
		return new(in.Key()), nil
	}
	if in, ok := lo.Find(inputs, func(ch channel.Channel) bool {
		return clocked(ch, clocks)
	}); ok {
		return new(in.Key()), nil
	}
	if len(inputs) > 0 {
		return new(inputs[0].Key()), nil
	}
	return nil, nil
}

// Clocks returns the clock of each channel among keys, as snap sees them: the index of
// a channel that no calculation writes, or zero when it has none. A calculated channel
// takes the clock of the channel at the end of its chain of timing reads, which is
// compiler.PickedClock for a stored channel with no index. It takes zero when that
// channel has none, since its stamps then come from arrival. A key with no channel has
// no entry.
func (s *Service) Clocks(
	ctx context.Context,
	snap gorp.Snapshot,
	keys channel.Keys,
) (map[channel.Key]channel.Key, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	var chs []channel.Channel
	if err := s.channels.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&chs).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	calcs, err := s.Outputs(ctx, snap, keys...)
	if err != nil {
		return nil, err
	}
	clocks := make(map[channel.Key]channel.Key, len(chs))
	for _, ch := range chs {
		c, calculated := calcs[ch.Key()]
		if !calculated {
			clocks[ch.Key()] = ch.Index()
			continue
		}
		source, err := s.primarySource(ctx, snap, c)
		if err != nil {
			return nil, err
		}
		clocks[ch.Key()] = source.Index()
		if source.Key() != 0 && !source.Virtual && source.Index() == 0 {
			clocks[ch.Key()] = compiler.PickedClock
		}
	}
	return clocks, nil
}

// primarySource returns the channel at the end of the chain of timing reads of c, the
// first channel of the chain that no calculation writes, as snap sees it. It returns
// the zero channel, which has no index, when the chain ends at no channel or comes back
// to a calculation it passed.
func (s *Service) primarySource(
	ctx context.Context,
	snap gorp.Snapshot,
	c Calculation,
) (channel.Channel, error) {
	passed := set.New(c.Output)
	for {
		p, ok, err := s.timingRead(ctx, snap, c)
		if err != nil || !ok || passed.Contains(p) {
			return channel.Channel{}, err
		}
		passed.Add(p)
		calcs, err := s.Outputs(ctx, snap, p)
		if err != nil {
			return channel.Channel{}, err
		}
		if next, ok := calcs[p]; ok {
			c = next
			continue
		}
		var chs []channel.Channel
		if err = s.channels.NewRetrieve().
			Where(channel.MatchKeys(p)).
			SkipMissingKeys().
			Entries(&chs).
			Exec(ctx, snap); err != nil || len(chs) == 0 {
			return channel.Channel{}, err
		}
		return chs[0], nil
	}
}

// timingRead returns the read of c whose stamps time it, as the compiler picks it: the
// one channel that its expression reads, or else its primary input. A stored primary
// can be one that the expression no longer reads. It returns false when neither exists.
// The primary input also times a calculation whose expression fails analysis.
func (s *Service) timingRead(
	ctx context.Context,
	snap gorp.Snapshot,
	c Calculation,
) (channel.Key, bool, error) {
	result, err := s.newAnalyzer(snap, resolver.New(s.channels, snap), nil).
		AnalyzeExpression(
			ctx,
			channel.Channel{
				Leaseholder: c.Output.Lease(),
				LocalKey:    c.Output.LocalKey(),
			},
			c.Expression,
			compiler.HasDerivative(c.Operations),
			c.Reads...,
		)
	_, unanalyzed := errors.AsType[*diagnostics.Diagnostics](err)
	if err != nil && !unanalyzed {
		return 0, false, err
	}
	if !unanalyzed && len(result.TextOrder) == 1 {
		return result.TextOrder[0], true, nil
	}
	return lo.FromPtr(c.Primary), c.Primary != nil, nil
}

// clocked returns true when ch has stamps that can time a calculation: it is stored, or
// clocks holds a clock for it, or it has an index when clocks holds none.
func clocked(ch channel.Channel, clocks map[channel.Key]channel.Key) bool {
	if !ch.Virtual {
		return true
	}
	if clock, ok := clocks[ch.Key()]; ok {
		return clock != 0
	}
	return ch.Index() != 0
}

// inputs returns the channels with keys, in the order of keys.
func (w Writer) inputs(
	ctx context.Context,
	keys channel.Keys,
) ([]channel.Channel, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	var chs []channel.Channel
	if err := w.channels.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		Entries(&chs).
		Exec(ctx, w.tx); err != nil {
		return nil, err
	}
	byKey := lo.KeyBy(chs, channel.Channel.Key)
	return lo.Map(keys, func(k channel.Key, _ int) channel.Channel {
		return byKey[k]
	}), nil
}

// setPrimary keeps the primary of c, which result analyzes, or picks one. A primary
// that named marks as the user's must be a read of c, and it must have a clock when
// another read has one. A primary that c no longer reads, or a kept one with no clock
// beside a read with one, gives way to a pick, as does none. clocks holds the clocks
// that Clocks returns for the reads of c.
func (w Writer) setPrimary(
	ctx context.Context,
	c *Calculation,
	result compiler.AnalysisResult,
	named bool,
	clocks map[channel.Key]channel.Key,
) error {
	read := c.Primary != nil && slices.Contains(result.Deps, *c.Primary)
	if named && !read {
		return validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"channel %s is not a channel that the expression reads",
			*c.Primary,
		), "primary")
	}
	inputs, err := w.inputs(ctx, result.TextOrder)
	if err != nil {
		return err
	}
	if read {
		if err = checkClock(*c.Primary, inputs, clocks); named || err == nil {
			return err
		}
	}
	c.Primary, err = w.svc.pick(ctx, inputs, clocks)
	return err
}

// checkClock returns an error wrapping validate.ErrValidation when primary, one of
// inputs, has no clock and another input has one. clocks holds the clocks that Clocks
// returns for inputs.
func checkClock(
	primary channel.Key,
	inputs []channel.Channel,
	clocks map[channel.Key]channel.Key,
) error {
	p, _ := lo.Find(
		inputs,
		func(ch channel.Channel) bool { return ch.Key() == primary },
	)
	if clocked(p, clocks) {
		return nil
	}
	timed, ok := lo.Find(
		inputs,
		func(ch channel.Channel) bool { return clocked(ch, clocks) },
	)
	if !ok {
		return nil
	}
	return validate.PathedError(errors.Wrapf(
		validate.ErrValidation,
		"channel %s has no stored timestamps, so it cannot time the calculation "+
			"while channel %s has them",
		p.Name,
		timed.Name,
	), "primary")
}

// samePrimary returns true when a and b hold the same primary, or both hold none.
func samePrimary(a, b *channel.Key) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

// Repick is a save that replaced the primary input of a calculation with one it picked,
// because the expression no longer reads the old primary, or the old primary has no
// clock while another input has one. A save that names a primary, a heal, and an
// upgrade make none.
type Repick struct {
	// Output is the key of the output of the calculation.
	Output channel.Key
	// From is the primary that the save replaced.
	From channel.Key
	// To is the primary that the save picked, or nil when the expression reads no
	// channel.
	To *channel.Key
}

// Repicks returns each Repick that the transaction of c made, in the order it made
// them.
func (s *Service) Repicks(c gorp.Commit) []Repick { return s.repicks.Of(c) }

// PrimaryMigration returns the migration that picks a primary, as a save does, for each
// calculation whose expression does not read its primary, or that has none. A
// calculation whose expression does not analyze changes only at its next save. It
// counts a failed read as pick does, and makes no Repick. A bare name reads no channel
// in a folder, so it runs after the migration that writes paths in the expressions.
func (s *Service) PrimaryMigration() gorp.Migration {
	return migrate.New(
		"v63_pick_calculation_primaries_by_path",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			var calcs []Calculation
			if err := gorp.BindValues(s.table.NewRetrieve(), &calcs).
				Exec(ctx, tx); err != nil {
				return err
			}
			pending := make(map[channel.Key]Calculation, len(calcs))
			for _, c := range calcs {
				pending[c.Output] = c
			}
			w := s.NewWriter(tx)
			for _, c := range calcs {
				if err := w.migratePrimary(ctx, c.Output, pending); err != nil {
					return err
				}
			}
			return nil
		},
	)
}

// migratePrimary picks and stores the primary of the calculation in pending that writes
// the channel with key, for PrimaryMigration, and removes it from pending. Each
// calculation in pending that it reads goes first, even when it keeps its own primary,
// since Clocks follows the primaries down to a channel with a clock.
func (w Writer) migratePrimary(
	ctx context.Context,
	key channel.Key,
	pending map[channel.Key]Calculation,
) error {
	c, ok := pending[key]
	if !ok {
		return nil
	}
	delete(pending, key)
	var output channel.Channel
	if err := w.channels.NewRetrieve().
		Where(channel.MatchKeys(c.Output)).
		Entry(&output).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	result, err := w.newAnalyzer().AnalyzeExpression(
		ctx,
		output,
		c.Expression,
		compiler.HasDerivative(c.Operations),
		c.Reads...,
	)
	if _, unanalyzed := errors.AsType[*diagnostics.Diagnostics](err); unanalyzed {
		return nil
	}
	if err != nil {
		return err
	}
	for _, k := range result.TextOrder {
		if err = w.migratePrimary(ctx, k, pending); err != nil {
			return err
		}
	}
	if c.Primary != nil && slices.Contains(result.Deps, *c.Primary) {
		return nil
	}
	inputs, err := w.inputs(ctx, result.TextOrder)
	if err != nil {
		return err
	}
	clocks, err := w.svc.Clocks(ctx, w.tx, result.TextOrder)
	if err != nil {
		return err
	}
	primary, err := w.svc.pick(ctx, inputs, clocks)
	if err != nil || samePrimary(c.Primary, primary) {
		return err
	}
	c.Primary = primary
	return w.table.NewCreate().Entry(&c).Exec(ctx, w.tx)
}
