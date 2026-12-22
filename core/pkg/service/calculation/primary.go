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
	"io"
	"slices"
	"sort"

	"github.com/samber/lo"
	stljoin "github.com/synnaxlabs/arc/stl/join"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// SamplesBefore returns the last n stored samples of ch before end, whatever their age:
// the samples that a join needs of ch to give an output from end on. It returns fewer
// when fewer exist, and can return more. See SamplesFrom for the parts.
func SamplesBefore(
	ctx context.Context,
	frm *framer.Service,
	ch channel.Channel,
	end telem.TimeStamp,
	n int64,
) ([]stljoin.Part, error) {
	return storedSamples(ctx, frm, ch, end, end, n, n)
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

// SamplesFrom returns the n newest stored samples of ch at or before at and each later
// one: what a live join whose first stamp is at can need from the store. It can also
// return samples from before those. Each part is one stretch of the store, on the clock
// and with the alignment that it has there, and the stamps of the parts rise. The
// samples have the data type of ch, and SamplesFrom returns only those after the last
// one that does not convert to it. It reads back from the newest sample, and stops
// after 65,536 samples or 64 MiB. A virtual channel stores none.
func SamplesFrom(
	ctx context.Context,
	frm *framer.Service,
	ch channel.Channel,
	at telem.TimeStamp,
	n int64,
) ([]stljoin.Part, error) {
	return storedSamples(ctx, frm, ch, at, telem.TimeStampMax, n, chunkOf(ch))
}

// SampleIterator reads the samples of one channel with their stamps.
type SampleIterator interface {
	// SeekLast moves the iterator after its last sample.
	SeekLast() bool
	// Prev reads the samples of the span before the iterator.
	Prev(span telem.TimeSpan) bool
	// Value returns the samples that the last Prev read.
	Value() framer.Frame
	// Error returns the error that stopped the iterator.
	Error() error
	io.Closer
}

// SamplesOf returns what SamplesFrom does, of the iterator that open opens over all of
// the samples of ch in chunks of chunkSize. It closes the iterator.
func SamplesOf(
	ch channel.Channel,
	at telem.TimeStamp,
	n int64,
	open func(chunkSize int64) (SampleIterator, error),
) ([]stljoin.Part, error) {
	it, err := open(chunkOf(ch))
	if err != nil {
		return nil, err
	}
	return readBack(it, ch, at, n)
}

// chunkOf returns how many samples of ch a read back takes at once.
func chunkOf(ch channel.Channel) int64 {
	if ch.DataType.IsVariable() {
		return 1
	}
	return loadChunk
}

// storedSamples returns what SamplesFrom does, of the samples before end. It reads
// chunk samples at a time.
func storedSamples(
	ctx context.Context,
	frm *framer.Service,
	ch channel.Channel,
	at, end telem.TimeStamp,
	n, chunk int64,
) ([]stljoin.Part, error) {
	if ch.Virtual {
		return nil, nil
	}
	it, err := frm.OpenIterator(ctx, framer.IteratorConfig{
		Keys:      channel.Keys{ch.Key()},
		Bounds:    telem.TimeRange{Start: telem.TimeStampMin, End: end},
		ChunkSize: chunk,
	})
	if err != nil {
		return nil, err
	}
	return readBack(it, ch, at, n)
}

// readBack returns the samples of ch from it that SamplesFrom returns, and closes it.
func readBack(
	it SampleIterator,
	ch channel.Channel,
	at telem.TimeStamp,
	n int64,
) ([]stljoin.Part, error) {
	var (
		// parts holds the newest part first, so that each step costs only its own
		// samples.
		parts       []stljoin.Part
		count, held int64
		size        telem.Size
	)
	for ok := it.SeekLast() && it.Prev(framer.IteratorAutoSpan); ok; {
		for _, p := range slices.Backward(partsOf(it.Value(), ch)) {
			parts = append(parts, p)
			count, size = count+p.Data.Len(), size+p.Data.Size()
			held += countTo(p.Time, at)
		}
		ok = held < n && count < mostSamples && size < mostBytes &&
			it.Prev(framer.IteratorAutoSpan)
	}
	if err := errors.Combine(it.Error(), it.Close()); err != nil {
		return nil, err
	}
	// A read never splits a stretch of equal stamps, which an upgraded root can hold,
	// and a join skips each of them after the first. When it needs only the last
	// sample, that one goes alone.
	if n == 1 && len(parts) > 0 && countTo(parts[0].Time, at) == parts[0].Time.Len() {
		parts = []stljoin.Part{lastOf(parts[0])}
	}
	parts = newestOf(parts, ch.DataType)
	slices.Reverse(parts)
	return parts, nil
}

// partsOf returns the samples of ch in fr with their stamps, a part for each series.
func partsOf(fr framer.Frame, ch channel.Channel) []stljoin.Part {
	var parts []stljoin.Part
	for _, data := range fr.Get(ch.Key()).Series {
		if data.Len() == 0 {
			continue
		}
		if ch.IsIndex {
			parts = append(parts, stljoin.Part{Data: data, Time: data})
			continue
		}
		bounds := data.AlignmentBounds()
		for _, time := range fr.Get(channel.Key(data.Clock)).Series {
			held := time.AlignmentBounds()
			if held.Lower > bounds.Lower || bounds.Upper > held.Upper {
				continue
			}
			from := int64(bounds.Lower - held.Lower)
			density := int64(telem.TimestampT.Density())
			time.Data = time.Data[from*density : (from+data.Len())*density]
			time.Alignment, time.Clock = data.Alignment, data.Clock
			parts = append(parts, stljoin.Part{Data: data, Time: time})
			break
		}
	}
	return parts
}

// countTo returns how many of stamps, which rise, are at or before at.
func countTo(stamps telem.Series, at telem.TimeStamp) int64 {
	return int64(sort.Search(int(stamps.Len()), func(i int) bool {
		return stamps.ValueAt[telem.TimeStamp](i) > at
	}))
}

// lastOf returns the last sample of p.
func lastOf(p stljoin.Part) stljoin.Part {
	return stljoin.Part{Data: p.Data.Last(), Time: p.Time.Last()}
}

// newestOf returns parts, the newest first, up to the first sample that does not
// convert to dt, converted to dt: a read gives each segment in its stored type, and a
// join takes one type. Of a part that holds such a sample, it keeps the last sample at
// most.
func newestOf(parts []stljoin.Part, dt telem.DataType) []stljoin.Part {
	for i, p := range parts {
		data, err := telem.Convert(p.Data, dt)
		if err == nil {
			parts[i].Data = data
			continue
		}
		p = lastOf(p)
		if p.Data, err = telem.Convert(p.Data, dt); err != nil {
			return parts[:i]
		}
		parts[i] = p
		return parts[:i+1]
	}
	return parts
}

// Clocks returns the clock of each channel among keys, as snap sees them: the index of
// a channel that no calculation writes, or zero when it has none. A calculation that
// reads one channel, or one that names a primary input among its reads, takes the clock
// of that channel, which is compiler.PickedClock for a stored channel with no index.
// Another calculation has the clock that compiler.OwnClock returns when a channel that
// it reads has a clock, and zero when none has, since its stamps then come from
// arrival. A key with no channel has no entry.
func (s *Service) Clocks(
	ctx context.Context,
	snap gorp.Snapshot,
	keys channel.Keys,
) (map[channel.Key]channel.Key, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	r := clockReader{
		svc:        s,
		snap:       snap,
		clocks:     make(map[channel.Key]channel.Key),
		pickedBase: make(set.Set[channel.Key]),
	}
	if err := r.read(ctx, keys); err != nil {
		return nil, err
	}
	clocks := lo.PickByKeys(r.clocks, keys)
	for key := range clocks {
		if r.pickedBase.Contains(key) {
			clocks[key] = 0
		}
	}
	return clocks, nil
}

// clockReader finds the clocks of channels for Clocks, with one read of each channel.
type clockReader struct {
	svc  *Service
	snap gorp.Snapshot
	// clocks holds the clock of each channel it passed: zero for a calculation that it
	// still reads, so a calculation that reads its own output ends the search.
	clocks map[channel.Key]channel.Key
	// pickedBase holds each stored channel with no index, whose entry in clocks is
	// compiler.PickedClock.
	pickedBase set.Set[channel.Key]
}

// read adds the clock of each channel among keys to r.
func (r *clockReader) read(ctx context.Context, keys channel.Keys) error {
	keys = lo.Reject(keys, func(k channel.Key, _ int) bool {
		_, ok := r.clocks[k]
		return ok
	})
	if len(keys) == 0 {
		return nil
	}
	var chs []channel.Channel
	if err := r.svc.channels.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&chs).
		Exec(ctx, r.snap); err != nil {
		return err
	}
	calcs, err := r.svc.Outputs(ctx, r.snap, keys...)
	if err != nil {
		return err
	}
	for _, ch := range chs {
		key := ch.Key()
		if c, ok := calcs[key]; ok {
			r.clocks[key] = 0
			if r.clocks[key], err = r.calculated(ctx, c); err != nil {
				return err
			}
			continue
		}
		r.clocks[key] = ch.Index()
		if ch.Index() == 0 && !ch.Virtual {
			r.clocks[key] = compiler.PickedClock
			r.pickedBase.Add(key)
		}
	}
	return nil
}

// calculated returns the clock of the output of c.
func (r *clockReader) calculated(
	ctx context.Context,
	c Calculation,
) (channel.Key, error) {
	reads, err := r.svc.timingReads(ctx, r.snap, c)
	if err != nil {
		return 0, err
	}
	if err = r.read(ctx, reads); err != nil {
		return 0, err
	}
	if len(reads) == 1 {
		return r.clocks[reads[0]], nil
	}
	if slices.ContainsFunc(reads, func(k channel.Key) bool {
		return r.clocks[k] != 0
	}) {
		return compiler.OwnClock(c.Output), nil
	}
	return 0, nil
}

// timingReads returns the reads of c that time it, as the compiler picks them: its
// primary input alone when its expression reads it, and else each channel that the
// expression reads. The primary input also times a calculation whose expression fails
// analysis.
func (s *Service) timingReads(
	ctx context.Context,
	snap gorp.Snapshot,
	c Calculation,
) (channel.Keys, error) {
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
		return nil, err
	}
	if c.Primary != nil &&
		(unanalyzed || slices.Contains(result.TextOrder, *c.Primary)) {
		return channel.Keys{*c.Primary}, nil
	}
	if unanalyzed {
		return nil, nil
	}
	return result.TextOrder, nil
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

// setPrimary checks the primary of c, which result analyzes. A primary that named marks
// as the user's must be a read of c, and it must have a clock when another read has
// one. Without named, setPrimary removes a primary that c no longer reads, and one with
// no clock beside a read with one. clocks holds the clocks that Clocks returns for the
// reads of c.
func (w Writer) setPrimary(
	ctx context.Context,
	c *Calculation,
	result compiler.AnalysisResult,
	named bool,
	clocks map[channel.Key]channel.Key,
) error {
	if c.Primary == nil {
		return nil
	}
	var err error
	if slices.Contains(result.Deps, *c.Primary) {
		inputs, readErr := w.inputs(ctx, result.TextOrder)
		if readErr != nil {
			return readErr
		}
		err = checkClock(*c.Primary, inputs, clocks)
	} else {
		err = validate.PathedError(errors.Wrapf(
			validate.ErrValidation,
			"channel %s is not a channel that the expression reads",
			*c.Primary,
		), "primary")
	}
	if named {
		return err
	}
	if err != nil {
		c.Primary = nil
	}
	return nil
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
