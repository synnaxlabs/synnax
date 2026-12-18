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

// LastSamples returns the last 17 stored samples of ch before end, or fewer when fewer
// exist, with the stamps of its index: the samples that a join holds for ch at its
// first stamp, which rate ch by their 16 intervals. A virtual channel stores none.
func LastSamples(
	ctx context.Context,
	frm *framer.Service,
	ch channel.Channel,
	end telem.TimeStamp,
) (data, time telem.Series, err error) {
	if ch.Virtual {
		return data, time, nil
	}
	fr, err := lastSamples(ctx, frm, channel.Keys{ch.Key()}, end)
	if err != nil {
		return data, time, err
	}
	return flatten(fr.Get(ch.Key())), flatten(fr.Get(ch.Index())), nil
}

// lastSamples returns the last 17 stored samples of each of keys before end, or fewer
// when fewer exist. Each series of a data channel comes with the stamps of its index
// for the same alignments, unless keys holds the index.
func lastSamples(
	ctx context.Context,
	frm *framer.Service,
	keys channel.Keys,
	end telem.TimeStamp,
) (framer.Frame, error) {
	it, err := frm.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      keys,
		Bounds:    telem.TimeRange{Start: telem.TimeStampMin, End: end},
		ChunkSize: rateSamples,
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

// medianInterval returns the median interval between the stamps of series, a read of an
// index, in the stretch of its newest sample: the samples whose alignments share the
// domain of that sample. It returns false when the stretch holds fewer than 2 samples.
func medianInterval(series []telem.Series) (telem.TimeSpan, bool) {
	var (
		newest telem.Alignment
		found  bool
	)
	for _, s := range series {
		if s.Len() > 0 {
			newest, found = max(newest, s.AlignmentBounds().Upper-1), true
		}
	}
	if !found {
		return 0, false
	}
	var stamps []telem.TimeStamp
	for _, s := range series {
		for i := range int(s.Len()) {
			if s.Alignment.AddSamples(uint32(i)).DomainIndex() == newest.DomainIndex() {
				stamps = append(stamps, s.ValueAt[telem.TimeStamp](i))
			}
		}
	}
	return median(stamps)
}

// median returns the median interval between stamps, or false for fewer than 2 stamps.
func median(stamps []telem.TimeStamp) (telem.TimeSpan, bool) {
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

// rating is what pick learns about the rate of an input.
type rating uint8

const (
	// unstored is an input with no stored samples.
	unstored rating = iota
	// unrated is an input whose read failed.
	unrated
	// rated is an input with a median interval.
	rated
)

// pick returns the primary of a calculation whose reads, in the order of their first
// use in its text, are inputs: the input with the smallest median interval in its
// newest stored stretch, the first on a tie. When no input has stored data, it is the
// first input that is not virtual, or else the first with a clock, or else the first.
// kept is a primary to keep, or nil: an automatic primary that is still a read with a
// clock. pick returns kept unless kept has no rate and another input has one, or kept
// has a rate and another input has an interval shorter by more than a tenth. A failed
// read of kept keeps it. unclocked holds the inputs that Unclocked returns. It returns
// nil for no inputs. An input whose read finds no stored channel has no stored data.
// pick gives a read that fails for another reason to the error handler, and rates no
// such input. It returns the error of ctx when a read fails after ctx ends.
func (s *Service) pick(
	ctx context.Context,
	inputs []channel.Channel,
	unclocked set.Set[channel.Key],
	kept *channel.Key,
) (*channel.Key, error) {
	var (
		best     *channel.Key
		bestSpan telem.TimeSpan
		keptSpan telem.TimeSpan
		keptRate = unstored
	)
	for _, in := range inputs {
		if in.Virtual {
			continue
		}
		span, r, err := s.rate(ctx, in, kept != nil && in.Key() == *kept)
		if err != nil {
			return nil, err
		}
		if kept != nil && in.Key() == *kept {
			keptSpan, keptRate = span, r
		}
		if r == rated && (best == nil || span < bestSpan) {
			best, bestSpan = new(in.Key()), span
		}
	}
	if kept != nil && (best == nil ||
		keptRate == unrated ||
		keptRate == rated && bestSpan >= keptSpan-keptSpan/10) {
		return kept, nil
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
		return clocked(ch, unclocked)
	}); ok {
		return new(in.Key()), nil
	}
	if len(inputs) > 0 {
		return new(inputs[0].Key()), nil
	}
	return nil, nil
}

// rate returns the median interval of in, a channel that is not virtual, in its newest
// stored stretch, and what pick learns from the read. When that stretch holds 1 sample
// and kept is true, it rates in by every sample of the read, so a writer that starts
// again does not move the primary. It gives a failed read to the error handler, unless
// the read finds no stored channel, and returns the error of ctx when a read fails
// after ctx ends.
func (s *Service) rate(
	ctx context.Context,
	in channel.Channel,
	kept bool,
) (telem.TimeSpan, rating, error) {
	fr, err := lastSamples(ctx, s.framer, channel.Keys{in.Index()}, telem.TimeStampMax)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, unstored, ctxErr
		}
		if errors.Is(err, query.ErrNotFound) {
			return 0, unstored, nil
		}
		s.handleError(errors.Wrapf(
			err,
			"failed to read the timestamps of channel %s to pick the primary input "+
				"of a calculation",
			in.Name,
		))
		return 0, unrated, nil
	}
	series := fr.Get(in.Index()).Series
	if span, ok := medianInterval(series); ok {
		return span, rated, nil
	}
	if !kept {
		return 0, unstored, nil
	}
	var stamps []telem.TimeStamp
	for _, ser := range series {
		for i := range int(ser.Len()) {
			stamps = append(stamps, ser.ValueAt[telem.TimeStamp](i))
		}
	}
	if span, ok := median(stamps); ok {
		return span, rated, nil
	}
	return 0, unstored, nil
}

// Unclocked returns the calculations among keys whose reads, through other
// calculations, reach no channel that is not virtual, and the virtual indexes among
// keys that time only such calculations. Such a channel stamps on arrival, so it has no
// clock to time another calculation. A channel that resets an operation times no
// output, so it does not count. Unclocked reads through snap.
func (s *Service) Unclocked(
	ctx context.Context,
	snap gorp.Snapshot,
	keys channel.Keys,
) (set.Set[channel.Key], error) {
	indexes, timed, err := s.virtualIndexes(ctx, snap, keys)
	if err != nil {
		return nil, err
	}
	calcs, err := s.Outputs(
		ctx,
		snap,
		slices.Concat(keys, channel.KeysFromChannels(timed))...,
	)
	if err != nil {
		return nil, err
	}
	unclocked := set.New[channel.Key]()
	for output := range calcs {
		reads, err := s.walk(ctx, snap, channel.Keys{output}, false)
		if err != nil {
			return nil, err
		}
		var chs []channel.Channel
		if len(reads) > 0 {
			if err = s.channels.NewRetrieve().
				Where(channel.MatchKeys(reads...)).
				Entries(&chs).
				Exec(ctx, snap); err != nil {
				return nil, err
			}
		}
		if !slices.ContainsFunc(chs, func(ch channel.Channel) bool {
			return !ch.Virtual
		}) {
			unclocked.Add(output)
		}
	}
	out := set.New[channel.Key]()
	for _, k := range keys {
		if unclocked.Contains(k) {
			out.Add(k)
		}
	}
	for _, idx := range indexes {
		if !slices.ContainsFunc(timed, func(ch channel.Channel) bool {
			return ch.Index() == idx && !unclocked.Contains(ch.Key())
		}) {
			out.Add(idx)
		}
	}
	return out, nil
}

// virtualIndexes returns the virtual indexes among keys and the channels that they
// time. A key with no channel is not an index.
func (s *Service) virtualIndexes(
	ctx context.Context,
	snap gorp.Snapshot,
	keys channel.Keys,
) (channel.Keys, []channel.Channel, error) {
	var chs []channel.Channel
	if err := s.channels.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&chs).
		Exec(ctx, snap); err != nil {
		return nil, nil, err
	}
	var indexes channel.Keys
	for _, ch := range chs {
		if ch.IsIndex && ch.Virtual {
			indexes = append(indexes, ch.Key())
		}
	}
	if len(indexes) == 0 {
		return nil, nil, nil
	}
	var timed []channel.Channel
	if err := s.channels.NewRetrieve().
		Where(s.channels.MatchIndexes(indexes...)).
		Entries(&timed).
		Exec(ctx, snap); err != nil {
		return nil, nil, err
	}
	return indexes, timed, nil
}

// clocked returns true when ch has a clock that can time a calculation: it has an
// index, and unclocked does not hold it.
func clocked(ch channel.Channel, unclocked set.Set[channel.Key]) bool {
	return ch.Index() != 0 && !unclocked.Contains(ch.Key())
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

// setPrimary keeps the named primary of c, which result analyzes, or picks one. A
// primary that named marks as one that the request names must be a read of c, and it
// must have a clock when another read has one. A named primary that c no longer reads,
// or one with no clock beside a read with one, gives way to a pick, as does an
// automatic one. The pick keeps an automatic primary that is still a read with a clock,
// unless pick finds a clearly faster input. A pick makes the primary automatic.
// unclocked holds the calculations among the reads of c that have no clock.
func (w Writer) setPrimary(
	ctx context.Context,
	c *Calculation,
	result compiler.AnalysisResult,
	named bool,
	unclocked set.Set[channel.Key],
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
	var kept *channel.Key
	if read {
		err = checkClock(*c.Primary, inputs, unclocked)
		if c.PrimaryNamed && (named || err == nil) {
			return err
		}
		if err == nil {
			kept = c.Primary
		}
	}
	c.Primary, err = w.svc.pick(ctx, inputs, unclocked, kept)
	c.PrimaryNamed = false
	return err
}

// checkClock returns an error wrapping validate.ErrValidation when primary, one of
// inputs, has no clock and another input has one. unclocked holds the inputs that
// Unclocked returns.
func checkClock(
	primary channel.Key,
	inputs []channel.Channel,
	unclocked set.Set[channel.Key],
) error {
	p, _ := lo.Find(
		inputs,
		func(ch channel.Channel) bool { return ch.Key() == primary },
	)
	if clocked(p, unclocked) {
		return nil
	}
	timed, ok := lo.Find(
		inputs,
		func(ch channel.Channel) bool { return clocked(ch, unclocked) },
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

// Repick is a save that replaced the primary input of a calculation with one it picked.
// A save that names a primary, a heal, and an upgrade make none.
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
// calculation that has none. A calculation whose expression does not analyze keeps none
// until its next save. It counts a failed read as pick does, and makes no Repick. It
// runs after Migration, so it sees the calculations that Migration builds.
func (s *Service) PrimaryMigration() gorp.Migration {
	return migrate.New(
		"v63_pick_calculation_primaries",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			var calcs []Calculation
			if err := gorp.BindValues(s.table.NewRetrieve(), &calcs).
				Exec(ctx, tx); err != nil {
				return err
			}
			w := s.NewWriter(tx)
			for _, c := range calcs {
				if c.Primary != nil {
					continue
				}
				if err := w.migratePrimary(ctx, c); err != nil {
					return err
				}
			}
			return nil
		},
	)
}

// migratePrimary picks and stores the primary of c for PrimaryMigration.
func (w Writer) migratePrimary(ctx context.Context, c Calculation) error {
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
	inputs, err := w.inputs(ctx, result.TextOrder)
	if err != nil {
		return err
	}
	unclocked, err := w.svc.Unclocked(ctx, w.tx, result.TextOrder)
	if err != nil {
		return err
	}
	primary, err := w.svc.pick(ctx, inputs, unclocked, nil)
	if err != nil || primary == nil {
		return err
	}
	c.Primary = primary
	return w.table.NewCreate().Entry(&c).Exec(ctx, w.tx)
}
