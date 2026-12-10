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
	"fmt"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// rateSamples is how many of the newest stored samples of an input rate it: the median
// of their 16 intervals.
const rateSamples = 17

// lastSamples returns the last rateSamples samples of each of keys, or fewer when fewer
// exist.
func lastSamples(
	ctx context.Context,
	frm *framer.Service,
	keys channel.Keys,
) (framer.Frame, error) {
	it, err := frm.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      keys,
		Bounds:    telem.TimeRangeMax,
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

// pick returns the primary of a calculation whose reads, in the order of their first
// use in its text, are inputs: the input with the smallest median interval in its
// newest stored stretch, the first on a tie. When no input has stored data, it is the
// first input that is not virtual, or else the first with an index, or else the first.
// It returns nil for no inputs. A failed read counts its input as having no stored
// data, and pick returns the failures as its error.
func (s *Service) pick(
	ctx context.Context,
	inputs []channel.Channel,
) (*channel.Key, error) {
	var (
		best     *channel.Key
		bestSpan telem.TimeSpan
		readErr  error
	)
	for _, in := range inputs {
		if in.Virtual {
			continue
		}
		fr, err := lastSamples(ctx, s.framer, channel.Keys{in.Index()})
		if err != nil {
			readErr = errors.Combine(readErr, errors.Wrapf(
				err,
				"failed to read the stored samples of channel %s",
				in.Name,
			))
			continue
		}
		span, ok := medianInterval(fr.Get(in.Index()).Series)
		if ok && (best == nil || span < bestSpan) {
			best, bestSpan = new(in.Key()), span
		}
	}
	if best != nil {
		return best, readErr
	}
	if in, ok := lo.Find(inputs, func(ch channel.Channel) bool {
		return !ch.Virtual
	}); ok {
		return new(in.Key()), readErr
	}
	if in, ok := lo.Find(inputs, func(ch channel.Channel) bool {
		return ch.Index() != 0
	}); ok {
		return new(in.Key()), readErr
	}
	if len(inputs) > 0 {
		return new(inputs[0].Key()), readErr
	}
	return nil, readErr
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
// that named marks as the user's must be a read of c, and it must have an index when
// another read has one. A primary that c no longer reads, or a kept one with no index
// beside a read with one, gives way to a pick, as does none.
func (w Writer) setPrimary(
	ctx context.Context,
	c *Calculation,
	result compiler.AnalysisResult,
	named bool,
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
		if err = checkClock(*c.Primary, inputs); named || err == nil {
			return err
		}
	}
	c.Primary, err = w.svc.pick(ctx, inputs)
	return err
}

// checkClock returns an error wrapping validate.ErrValidation when primary, one of
// inputs, has no index and another input has one.
func checkClock(primary channel.Key, inputs []channel.Channel) error {
	p, _ := lo.Find(
		inputs,
		func(ch channel.Channel) bool { return ch.Key() == primary },
	)
	if p.Index() != 0 {
		return nil
	}
	timed, ok := lo.Find(
		inputs,
		func(ch channel.Channel) bool { return ch.Index() != 0 },
	)
	if !ok {
		return nil
	}
	return validate.PathedError(errors.Wrapf(
		validate.ErrValidation,
		"channel %s has no index, so it cannot time the calculation while channel %s has one",
		p.Name,
		timed.Name,
	), "primary")
}

// samePrimary returns true when a and b hold the same primary, or both hold none.
func samePrimary(a, b *channel.Key) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

// announcePrimary sets the status of c, which writes output, to say that a save
// replaced old with the primary of c, since c no longer reads old, or old has no index
// while another read has one.
func (w Writer) announcePrimary(
	ctx context.Context,
	output channel.Channel,
	c Calculation,
	old channel.Key,
) error {
	keys := channel.Keys{old}
	if c.Primary != nil {
		keys = append(keys, *c.Primary)
	}
	chs, err := w.inputs(ctx, keys)
	if err != nil {
		return err
	}
	var description string
	switch {
	case c.Primary == nil:
		description = fmt.Sprintf(
			"The expression no longer reads %s, and it reads no other channel, so the "+
				"calculation has no primary input.",
			chs[0].Name,
		)
	case slices.Contains(c.Reads, old):
		description = fmt.Sprintf(
			"Channel %s has no index while another input has one, so %s is the "+
				"primary input now.",
			chs[0].Name,
			chs[1].Name,
		)
	default:
		description = fmt.Sprintf(
			"The expression no longer reads %s, so %s is the primary input now.",
			chs[0].Name,
			chs[1].Name,
		)
	}
	return w.svc.status.NewWriter(w.tx).Set(ctx, &Status{
		Owner:       new(ResourceID(c.Key)),
		Name:        output.Name,
		Variant:     status.VariantInfo,
		Message:     "Primary input changed",
		Description: description,
		Time:        telem.Now(),
	})
}

// PrimaryMigration returns the migration that picks a primary, as a save does, for each
// calculation that has none. A calculation whose expression does not analyze keeps none
// until its next save. A failed read counts its input as having no stored data, with a
// warning. It runs after Migration, so it sees the calculations that Migration builds.
func (s *Service) PrimaryMigration() gorp.Migration {
	return migrate.New(
		"v63_pick_calculation_primaries",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var calcs []Calculation
			if err := s.table.NewRetrieve().Entries(&calcs).Exec(ctx, tx); err != nil {
				return err
			}
			w := s.NewWriter(tx)
			for _, c := range calcs {
				if c.Primary != nil {
					continue
				}
				if err := w.migratePrimary(ctx, ins, c); err != nil {
					return err
				}
			}
			return nil
		},
	)
}

// migratePrimary picks and stores the primary of c for PrimaryMigration.
func (w Writer) migratePrimary(
	ctx context.Context,
	ins alamos.Instrumentation,
	c Calculation,
) error {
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
	primary, readErr := w.svc.pick(ctx, inputs)
	if readErr != nil {
		ins.L.Warn(
			"picked the primary of a calculation as if the inputs that failed to "+
				"read had no stored data",
			zap.String("output", output.Name),
			zap.Error(readErr),
		)
	}
	if primary == nil {
		return nil
	}
	c.Primary = primary
	return w.table.NewCreate().Entry(&c).Exec(ctx, w.tx)
}
