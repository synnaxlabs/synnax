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
	"encoding/binary"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// holds reports whether p holds the stamp of the sample at alignment a.
func holds(p state.Pointer, a telem.Alignment) bool {
	return a.DomainIndex() == p.Alignment.DomainIndex() &&
		a.SampleIndex() >= p.Alignment.SampleIndex() &&
		a.SampleIndex()-p.Alignment.SampleIndex() < p.Samples
}

// placer finds the stored stamp of each sample of a writer that does not write its
// clock. A writer with a source brings the time of each sample, which must be the stamp
// of a stored sample of the source. The samples of a writer with no source lie on the
// visible stamps of the clock, one per sample, from the stamp that equals start on.
type placer struct {
	e     *engine
	start telem.TimeStamp
	// source is the key whose stored samples have the times of the samples, or zero.
	// times is then the key of the series of times in a frame: the clock of the source
	// at start, which Writer.Clocks names.
	source ChannelKey
	times  *logKey
	// clock, next, and last are the clock of the last placed sample, the alignment
	// after it, and its stamp. Before the first one, next is zero, and last lies before
	// start.
	clock ChannelKey
	next  telem.Alignment
	last  telem.TimeStamp
}

// piece is the samples of a write on stamps of clock that follow each other from
// alignment, and times holds those stamps.
type piece struct {
	alignment telem.Alignment
	samples   uint32
	clock     ChannelKey
	times     telem.Series
}

func (p piece) first() telem.TimeStamp { return p.times.ValueAt[telem.TimeStamp](0) }

func (p piece) last() telem.TimeStamp { return p.times.ValueAt[telem.TimeStamp](-1) }

// count places n samples of a writer with no source on the next visible stamps of the
// clock. It returns an error that wraps index.ErrDiscontinuous when the clock holds
// fewer.
func (p *placer) count(pieces []piece, n uint32) ([]piece, error) {
	if n > 0 && p.next == 0 {
		if err := p.findStart(); err != nil {
			return pieces, err
		}
	}
	for first := true; n > 0; first = false {
		r, ok, err := p.e.nextPointer(p.clock, max(p.last, p.start))
		if err == nil && ok && !holds(r.Pointer, p.next) {
			r, ok, err = p.e.nextPointer(p.clock, p.last+1)
		}
		if err != nil {
			return pieces, err
		}
		// The read stays in one pointer, so it reads no part that holds none of the
		// samples.
		follows := ok && holds(r.Pointer, p.next)
		if ok && !follows {
			p.next = r.Pointer.Alignment
		}
		var stamps telem.Series
		if ok {
			end := r.Pointer.Alignment.AddSamples(r.Pointer.Samples)
			stamps, err = stampSeries(
				p.e,
				p.clock,
				p.next,
				min(n, uint32(end-p.next)),
				p.last,
			)
			if err != nil {
				return pieces, err
			}
		}
		k := uint32(stamps.Len())
		if k == 0 {
			return pieces, errors.Wrapf(
				index.ErrDiscontinuous,
				"clock <%d> has no stamp after %v for the last %d samples",
				p.clock,
				p.last,
				n,
			)
		}
		if follows && !first {
			last := &pieces[len(pieces)-1]
			last.samples += k
			last.times.Data = append(last.times.Data, stamps.Data...)
			last.times.TimeRange.End = stamps.TimeRange.End
		} else {
			pieces = append(pieces, piece{
				alignment: p.next,
				samples:   k,
				clock:     p.clock,
				times:     stamps,
			})
		}
		p.next, p.last, n = p.next.AddSamples(k), pieces[len(pieces)-1].last(), n-k
	}
	return pieces, nil
}

// findStart sets next to the visible stamp of the clock that equals start. It returns
// an error that wraps index.ErrDiscontinuous when there is none.
func (p *placer) findStart() error {
	a, found, err := stampAt(p.e, p.clock, p.start)
	if err != nil {
		return err
	}
	if !found {
		return errors.Wrapf(
			index.NewDiscontinuousStampError(p.start),
			"clock <%d>",
			p.clock,
		)
	}
	p.next = a
	return nil
}

// minLookup is the least number of stamps that a lookup reads at once, so that a write
// of a few samples finds the time of the next one without a search.
const minLookup = 64

// lookup places a sample on the stored sample of the source at each of times, in order.
// It returns an error that wraps validate.ErrValidation, and names the time, when the
// source holds no such sample, and when a time does not come after the last placed
// sample or comes before the time in front of it. A time that times holds more than
// once takes one sample of the source each, as many as the source holds.
func (p *placer) lookup(pieces []piece, times telem.Series) ([]piece, error) {
	if err := p.checkTimes(times); err != nil {
		return pieces, err
	}
	for i, n := 0, int(times.Len()); i < n; {
		at := times.ValueAt[telem.TimeStamp](i)
		r, ok, err := p.e.nextPointer(p.source, at)
		if err != nil {
			return pieces, err
		}
		if !ok || r.Pointer.First > at {
			return pieces, p.noSample(times, i)
		}
		if pieces, i, err = p.match(pieces, times, i, r); err != nil {
			return pieces, err
		}
	}
	at := 0
	for i := range pieces {
		pc := &pieces[i]
		end := at + int(pc.samples)*stampSize
		pc.times = telem.Series{
			DataType:  telem.TimestampT,
			Data:      times.Data[at:end],
			Alignment: pc.alignment,
			Clock:     pc.clock,
		}
		pc.times.TimeRange = telem.TimeRange{Start: pc.first(), End: pc.last() + 1}
		at = end
	}
	return pieces, nil
}

// match places the samples from the one at index i on that have a time up to the last
// stamp of r, a pointer of the source that ends at or after the time at i. It returns
// the index of the first sample after them.
func (p *placer) match(
	pieces []piece,
	times telem.Series,
	i int,
	r state.Ref,
) ([]piece, int, error) {
	n := int(times.Len())
	clock, ptr := r.Segment.Clock, r.Pointer
	end := ptr.Alignment.AddSamples(ptr.Samples)
	// next is the alignment of the first stamp to read, or zero when a search must find
	// it. Its stamp lies at or after from.
	var next telem.Alignment
	from := p.last
	if p.next != 0 && clock == p.clock && holds(ptr, p.next) {
		next = p.next
	}
	size := max(n-i, minLookup)
	for i < n && times.ValueAt[telem.TimeStamp](i) <= ptr.Last {
		at := times.ValueAt[telem.TimeStamp](i)
		if next == 0 {
			var (
				found bool
				err   error
			)
			if next, found, err = stampAt(p.e, clock, at); err != nil {
				return pieces, i, err
			}
			if !found || !holds(ptr, next) {
				return pieces, i, p.noSample(times, i)
			}
			from = at
		}
		stamps, err := stampSeries(
			p.e,
			clock,
			next,
			uint32(min(size, int(end-next))),
			from,
		)
		if err != nil {
			return pieces, i, err
		}
		read := int(stamps.Len())
		if read == 0 {
			return pieces, i, p.noSample(times, i)
		}
		before := i
		if pieces, i, err = p.take(pieces, times, i, stamps); err != nil {
			return pieces, i, err
		}
		from = stamps.ValueAt[telem.TimeStamp](-1)
		next = next.AddSamples(uint32(read))
		// A stamp equal to from can follow, which only the next read finds.
		if i < n && i-before < read && times.ValueAt[telem.TimeStamp](i) > from {
			next, size = 0, max(n-i, minLookup)
			continue
		}
		size *= 2
	}
	return pieces, i, nil
}

// take places the samples from the one at index i on that have a time in stamps, which
// are stamps of the source that follow each other. It returns the index of the first
// sample after them.
func (p *placer) take(
	pieces []piece,
	times telem.Series,
	i int,
	stamps telem.Series,
) ([]piece, int, error) {
	for j := 0; j < int(stamps.Len()) && i < int(times.Len()); j++ {
		stamp := stamps.ValueAt[telem.TimeStamp](j)
		at := times.ValueAt[telem.TimeStamp](i)
		if stamp < at {
			continue
		}
		if stamp > at {
			return pieces, i, p.noSample(times, i)
		}
		a := stamps.Alignment.AddSamples(uint32(j))
		pieces = p.put(pieces, stamps.Clock, a, stamp)
		i++
	}
	return pieces, i, nil
}

// put places the next sample on the stamp at of clock at alignment a. It grows the last
// piece when a follows it.
func (p *placer) put(
	pieces []piece,
	clock ChannelKey,
	a telem.Alignment,
	at telem.TimeStamp,
) []piece {
	if len(pieces) > 0 && clock == p.clock && a == p.next {
		pieces[len(pieces)-1].samples++
	} else {
		pieces = append(pieces, piece{alignment: a, samples: 1, clock: clock})
	}
	p.clock, p.next, p.last = clock, a.AddSamples(1), at
	return pieces
}

// checkTimes checks that times go forward: the first one from after the last placed
// sample, and none before the one in front of it.
func (p *placer) checkTimes(times telem.Series) error {
	prev := p.last
	for i := range int(times.Len()) {
		at := times.ValueAt[telem.TimeStamp](i)
		if i == 0 && p.next == 0 && at < p.start {
			return errors.Wrapf(
				validate.ErrValidation,
				"time out of order: timestamp %v at sample 0 is before the start %v of "+
					"the writer",
				at,
				p.start,
			)
		}
		if at < prev || (i == 0 && at == prev) {
			return errors.Wrapf(
				validate.ErrValidation,
				"time out of order: timestamp %v at sample %d must be after %v",
				at,
				i,
				prev,
			)
		}
		prev = at
	}
	return nil
}

// noSample returns the error of the time at index i of times, at which the source holds
// no sample, or no other one when the time in front of it is the same.
func (p *placer) noSample(times telem.Series, i int) error {
	at := times.ValueAt[telem.TimeStamp](i)
	text := "has no stored sample at %v, the time of sample %d"
	if i > 0 && times.ValueAt[telem.TimeStamp](i-1) == at {
		text = "has no stored sample at %v for each time that the write holds it, up " +
			"to sample %d"
	}
	return errors.Wrap(
		channel.Wrap(p.source, errors.Wrapf(validate.ErrValidation, text, at, i)),
		"time",
	)
}

// stampAt returns the alignment of the first visible stamp of clock that equals at, and
// true, or false when there is none.
func stampAt(
	e *engine,
	clock ChannelKey,
	at telem.TimeStamp,
) (telem.Alignment, bool, error) {
	r, ok, err := e.nextPointer(clock, at)
	if err != nil || !ok || r.Pointer.First > at {
		return 0, false, err
	}
	k, stamp, err := searchStamps(e, clock, r, at)
	if err != nil || stamp != at {
		return 0, false, err
	}
	return r.Pointer.Alignment.AddSamples(uint32(k)), true, nil
}

// clockOfSample returns the clock of the visible sample of source stamped at, and true,
// or false when there is none.
func clockOfSample(
	e *engine,
	source ChannelKey,
	at telem.TimeStamp,
) (ChannelKey, bool, error) {
	r, ok, err := e.nextPointer(source, at)
	if err != nil || !ok || r.Pointer.First > at {
		return 0, false, err
	}
	a, found, err := stampAt(e, r.Segment.Clock, at)
	return r.Segment.Clock, found && holds(r.Pointer, a), err
}

// searchStamps returns the index in ref's pointer of the first stamp of clock at or
// after at, and that stamp.
func searchStamps(
	e *engine,
	clock ChannelKey,
	ref state.Ref,
	at telem.TimeStamp,
) (int, telem.TimeStamp, error) {
	rd := e.files.reader()
	defer e.files.giveReader(rd)
	sr := openStamps(e, rd, clock, &state.Edge{Ref: ref, Stamps: []state.Ref{ref}})
	k, stamp, err := sr.search(at, false)
	return k, stamp, errors.Join(err, sr.close())
}

// stampSeries returns the stamps of clock of the first of the n samples from alignment
// a whose stamps the visible pointers hold, as a series at a. Their stamps lie at or
// after from. It reads them in one read for each stored pointer. The series is empty
// when no sample has a stamp.
func stampSeries(
	e *engine,
	clock ChannelKey,
	a telem.Alignment,
	n uint32,
	from telem.TimeStamp,
) (telem.Series, error) {
	s := telem.Series{DataType: telem.TimestampT, Alignment: a, Clock: clock}
	edge, err := stampEdge(e, clock, a, n, from)
	if err != nil {
		return telem.Series{}, err
	}
	if edge.Pointer.Samples == 0 {
		return s, nil
	}
	s.Data = make([]byte, int(edge.Pointer.Samples)*stampSize)
	rd := e.files.reader()
	defer e.files.giveReader(rd)
	sr := openStamps(e, rd, clock, edge)
	if err = errors.Join(sr.read(s.Data), sr.close()); err != nil {
		return telem.Series{}, err
	}
	first := telem.TimeStamp(binary.LittleEndian.Uint64(s.Data))
	last := telem.TimeStamp(binary.LittleEndian.Uint64(s.Data[len(s.Data)-stampSize:]))
	s.TimeRange = telem.TimeRange{Start: first, End: last + 1}
	return s, nil
}

// stampEdge returns the edge of the stamped prefix of the n samples from alignment a:
// its pointer holds the k samples whose stamps of clock the visible pointers hold, and
// its stamps those pointers. Their stamps lie at or after from.
func stampEdge(
	e *engine,
	clock ChannelKey,
	a telem.Alignment,
	n uint32,
	from telem.TimeStamp,
) (*state.Edge, error) {
	edge := &state.Edge{
		Pointer: state.Pointer{Alignment: a, Samples: n},
	}
	// need is the alignment of the first sample that no pointer in edge holds yet. The
	// pointers must touch, from a to the last sample.
	need, end := a, a.AddSamples(n)
	for need < end {
		ref, ok, err := e.nextPointer(clock, from)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		p := ref.Pointer
		from = p.Last + 1
		if p.Alignment.DomainIndex() != a.DomainIndex() ||
			p.Alignment.AddSamples(p.Samples) <= need {
			continue
		}
		if !holds(p, need) {
			break
		}
		edge.Stamps = append(edge.Stamps, ref)
		need = p.Alignment.AddSamples(p.Samples)
	}
	edge.Pointer.Samples = min(need.SampleIndex(), end.SampleIndex()) - a.SampleIndex()
	return edge, nil
}

// stampPlan is the place of each sample of the checked frame of a writer that does not
// write its clock, which the prepare of a write finds. after is the placer once the
// write stores the samples. durable holds the pieces whose stamps a wait of an earlier
// prepare of the write found durable.
type stampPlan struct {
	pieces  []piece
	after   placer
	durable []piece
}

// place finds the stamp of each sample of the checked frame of w, a writer that does
// not write its clock, and stores nothing. When one of them has none, it returns an
// error, and w stays as it was. A source that db deletes has no samples.
func (w *logWriter) place(db *DB) error {
	if w.stamps == nil || w.in.n == 0 || w.in.held || w.in.taking {
		return nil
	}
	w.plan.after = *w.stamps
	var err error
	switch source := w.stamps.source; {
	case source == 0:
		w.plan.pieces, err = w.plan.after.count(w.plan.pieces[:0], uint32(w.in.n))
	case db.engine.gone(source):
		err = w.stamps.noSample(w.in.times, 0)
	default:
		w.plan.pieces, err = w.plan.after.lookup(w.plan.pieces[:0], w.in.times)
	}
	if err != nil {
		return w.timeError(err)
	}
	return nil
}

// dropPlan forgets the placement of a write that ended. Its pieces hold the times of
// the caller.
func (w *logWriter) dropPlan() {
	clear(w.plan.pieces)
	clear(w.plan.durable)
	w.plan.pieces, w.plan.durable = w.plan.pieces[:0], w.plan.durable[:0]
}

// writeData writes the samples of each series of fr, from a writer that does not write
// its clock, at the places that the prepare of the write found, except the keys for
// which skip returns true. Each piece of a series streams as its own series with the
// alignment of its first stamp. A streamed writer follows the series of each piece with
// its stamps.
func (w *logWriter) writeData(
	ctx context.Context,
	fr Frame,
	skip func(ChannelKey) bool,
) (Frame, bool, error) {
	defer w.dropPlan()
	if w.stamps.source != 0 {
		// Each piece brings its times below, under the clock of its samples.
		fr = fr.ExcludeKeys([]ChannelKey{w.stamps.times.ch.Key})
	}
	keys, whole := fr.RawKeys(), w.cut(fr, skip)
	wrote := slices.ContainsFunc(w.cuts, func(at int) bool { return at >= 0 })
	if !wrote {
		if w.stamps.source == 0 {
			*w.stamps = w.plan.after
		}
		return fr.ExcludeKeys(w.excluded), len(w.excluded) > 0, nil
	}
	for j, p := range w.plan.pieces {
		if p.clock != w.clock {
			if err := w.moveClock(ctx, p.clock, p.first()); err != nil {
				return fr, false, err
			}
		}
		for i := range whole {
			if w.cuts[i] < 0 {
				continue
			}
			lk, s := w.byKey[keys[i]], whole[i]
			to := w.cuts[i] + sampleBytes(s, w.cuts[i], p.samples)
			s.Data, s.Alignment = s.Data[w.cuts[i]:to], p.alignment
			if w.streamed || w.stamps.source != 0 {
				s.Clock = p.clock
			}
			if err := w.store(ctx, lk, keyRange{
				alignment: p.alignment,
				samples:   p.samples,
				first:     p.first(),
				last:      p.last(),
			}, p.times, s.Data); err != nil {
				w.putBack()
				return fr, false, err
			}
			if j == 0 {
				fr.SetRawSeriesAt(i, s)
			} else {
				fr = fr.Append(keys[i], s)
			}
			w.cuts[i] = to
		}
		w.samples += p.samples
		if w.streamed {
			fr = fr.Append(p.clock, p.times)
		}
	}
	*w.stamps = w.plan.after
	return fr.ExcludeKeys(w.excluded), len(w.excluded) > 0, nil
}

// cut sets cuts to 0 for each series of fr that the writer writes, and to -1 for the
// others and for the keys for which skip returns true, which it excludes and whose open
// range it closes. It returns the series of fr.
func (w *logWriter) cut(fr Frame, skip func(ChannelKey) bool) []telem.Series {
	w.cuts, w.whole = w.cuts[:0], w.whole[:0]
	for i, k := range fr.RawKeys() {
		w.whole = append(w.whole, fr.RawSeriesAt(i))
		lk, ok := w.byKey[k]
		switch {
		case !ok || fr.ShouldExcludeRaw(i):
			w.cuts = append(w.cuts, -1)
		case skip != nil && skip(k):
			lk.closeRange()
			w.excluded = append(w.excluded, k)
			w.cuts = append(w.cuts, -1)
		default:
			w.cuts = append(w.cuts, 0)
		}
	}
	return w.whole
}

// checkStamps checks for the keys of batch, of a writer that does not write its clock,
// that the clock still stores the stamps that their samples took at their writes. A
// failed sync of the clock takes them back. It sets end to the last of them.
func (w *logWriter) checkStamps() error {
	var checked []keyRange
	for _, lk := range w.batch {
		ready := lk.ready()
		w.end = max(w.end, ready[len(ready)-1].last)
		if w.unstored || slices.EqualFunc(checked, ready, keyRange.sameSamples) {
			continue
		}
		for rest := ready; len(rest) > 0; {
			n, err := checkRanges(w.e, w.clock, rest)
			if err != nil {
				return channel.Wrap(lk.ch.Key, err)
			}
			rest = rest[n:]
		}
		checked = ready
	}
	return nil
}

// sameSamples returns true when r and o hold the same samples at the same stamps.
func (r keyRange) sameSamples(o keyRange) bool {
	return r.alignment == o.alignment && r.samples == o.samples &&
		r.first == o.first && r.last == o.last
}

// checkRanges checks that clock stores the first and the last stamp of the first ranges
// at their alignments, and returns the number of ranges that it checked, at least one.
// It reads the ranges of one stretch through one reader, up to a hole in the clock.
func checkRanges(e *engine, clock ChannelKey, ranges []keyRange) (int, error) {
	from := ranges[0].alignment
	n, end := 0, from
	for n < len(ranges) && ranges[n].alignment >= end &&
		ranges[n].alignment.DomainIndex() == from.DomainIndex() {
		end = ranges[n].alignment.AddSamples(ranges[n].samples)
		n++
	}
	edge, err := stampEdge(e, clock, from, uint32(end-from), ranges[0].first)
	if err != nil {
		return 0, err
	}
	rd := e.files.reader()
	defer e.files.giveReader(rd)
	sr := openStamps(e, rd, clock, edge)
	for i, r := range ranges[:n] {
		at := int(r.alignment - from)
		if at+int(r.samples) > int(edge.Pointer.Samples) {
			if i > 0 {
				return i, sr.close()
			}
			return 0, errors.Join(goneError(clock, r), sr.close())
		}
		first, err := sr.at(at)
		last := first
		if err == nil && r.samples > 1 {
			last, err = sr.at(at + int(r.samples) - 1)
		}
		if err == nil && (first != r.first || last != r.last) {
			err = goneError(clock, r)
		}
		if err != nil {
			return 0, errors.Join(err, sr.close())
		}
	}
	return n, sr.close()
}

// goneError returns the error of the samples of r, whose stamps clock no longer stores.
func goneError(clock ChannelKey, r keyRange) error {
	return errors.Wrapf(
		index.ErrDiscontinuous,
		"clock <%d> took back the stamps of %d samples from %v to %v",
		clock,
		r.samples,
		r.first,
		r.last,
	)
}

// sampleBytes returns the number of bytes of the n samples of s that start at byte
// offset from.
func sampleBytes(s telem.Series, from int, n uint32) int {
	if !s.DataType.IsVariable() {
		return int(n) * int(s.DataType.Density())
	}
	at := from
	for range n {
		_, size := telem.UnmarshalVariableSample(s.Data[at:])
		at += size
	}
	return at - from
}
