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
// exist, with their stamps: the samples that a join holds for ch at its first stamp,
// which rate ch by their 16 intervals. A virtual channel stores none.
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
	stamps := telem.MultiSeries{Series: stampsOf(fr, ch)}
	return flatten(fr.Get(ch.Key())), flatten(stamps), nil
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

// Clocks returns the clock of each channel among keys, as snap sees them: the index of
// a channel that no calculation writes, or zero when it has none. A calculated channel
// takes the clock of the channel at the end of its chain of primary inputs, which is
// compiler.PickedClock for a stored channel with no index. It takes zero when Unclocked
// holds it, since its stamps then come from arrival. A key with no channel has no
// entry.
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
	unclocked, err := s.Unclocked(ctx, snap, keys)
	if err != nil {
		return nil, err
	}
	clocks := make(map[channel.Key]channel.Key, len(chs))
	for _, ch := range chs {
		c, calculated := calcs[ch.Key()]
		switch {
		case !calculated:
			clocks[ch.Key()] = ch.Index()
		case unclocked.Contains(ch.Key()):
			clocks[ch.Key()] = 0
		default:
			source, err := s.primarySource(ctx, snap, c)
			if err != nil {
				return nil, err
			}
			clocks[ch.Key()] = source.Index()
			if source.Key() != 0 && !source.Virtual && source.Index() == 0 {
				clocks[ch.Key()] = compiler.PickedClock
			}
		}
	}
	return clocks, nil
}

// primarySource returns the channel at the end of the chain of primary inputs of c, the
// first channel of the chain that no calculation writes, as snap sees it. It returns
// the zero channel, which has no index, when the chain ends at no channel or comes back
// to a calculation it passed.
func (s *Service) primarySource(
	ctx context.Context,
	snap gorp.Snapshot,
	c Calculation,
) (channel.Channel, error) {
	passed := set.New(c.Output)
	for c.Primary != nil && !passed.Contains(*c.Primary) {
		p := *c.Primary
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
	return channel.Channel{}, nil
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
	clocks, err := w.svc.Clocks(ctx, w.tx, result.TextOrder)
	if err != nil {
		return err
	}
	primary, err := w.svc.pick(ctx, inputs, clocks)
	if err != nil || primary == nil {
		return err
	}
	c.Primary = primary
	return w.table.NewCreate().Entry(&c).Exec(ctx, w.tx)
}
