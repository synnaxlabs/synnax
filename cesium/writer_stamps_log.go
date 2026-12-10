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
	"math"
	"slices"

	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// holds reports whether p holds the stamp of the sample at alignment a.
func holds(p state.Pointer, a telem.Alignment) bool {
	return a.DomainIndex() == p.Alignment.DomainIndex() &&
		a.SampleIndex() >= p.Alignment.SampleIndex() &&
		a.SampleIndex()-p.Alignment.SampleIndex() < p.Samples
}

// refOf returns the pointer of r with its segment.
func refOf(r state.Range) state.Ref {
	return state.Ref{Segment: *r.Segment, Pointer: r.Pointer}
}

// placer places the samples of a writer that does not write its clock on the stored
// stamps of the clock, one per sample, from the stamp that equals start on. Samples
// that reach the end of a run of stamps go on in the next run in time.
type placer struct {
	e     *engine
	clock ChannelKey
	start telem.TimeStamp
	// cur is the pointer that holds the stamp of the next sample, next the alignment of
	// that stamp, and placed the number of samples placed. started is false until the
	// first sample has a stamp.
	cur     state.Ref
	next    telem.Alignment
	placed  int64
	started bool
	// stored is true for a writer that stores its samples.
	stored bool
	// stopped is true once a sample had no stored stamp. No later sample gets a stamp.
	// For a stored writer, err is the error of that sample. The samples with no stamp
	// stream with alignment number unstored, from the numbers of data that is not
	// stored, and unstamped counts those in that number.
	stopped             bool
	err                 error
	unstored, unstamped uint32
	pieces              []piece
}

// piece is the samples of a write whose stamps touch, and from is the first stamp of
// the stored pointer that holds the stamp of its first sample.
type piece struct {
	alignment telem.Alignment
	samples   uint32
	from      telem.TimeStamp
}

// place places n samples, and returns the pieces of those that have stored stamps, in
// order. When the pieces hold fewer than n samples, the rest have no stored stamp.
func (p *placer) place(ctx context.Context, n uint32) ([]piece, error) {
	p.pieces = p.pieces[:0]
	for n > 0 && !p.stopped {
		left := p.left()
		if left == 0 {
			if err := p.advance(ctx); err != nil {
				return nil, err
			}
			continue
		}
		k := min(n, left)
		p.extend(k)
		p.next = p.next.AddSamples(k)
		p.placed += int64(k)
		n -= k
	}
	return p.pieces, nil
}

// extend adds k samples from next to the last piece when they touch it, as after the
// writer of the clock extended cur, and otherwise starts a piece.
func (p *placer) extend(k uint32) {
	if n := len(p.pieces); n > 0 {
		last := &p.pieces[n-1]
		if last.alignment.AddSamples(last.samples) == p.next {
			last.samples += k
			return
		}
	}
	p.pieces = append(p.pieces, piece{
		alignment: p.next,
		samples:   k,
		from:      p.cur.Pointer.First,
	})
}

// left returns the number of stamps of cur from next on.
func (p *placer) left() uint32 {
	if !p.started {
		return 0
	}
	cur := p.cur.Pointer
	return cur.Alignment.SampleIndex() + cur.Samples - p.next.SampleIndex()
}

// advance moves cur to the pointer that holds the next stamp: the pointer of start at
// the first sample, cur again when its writer extended it, and otherwise the next
// pointer in time. It sets err when the clock holds no such stamp.
func (p *placer) advance(ctx context.Context) error {
	ch := p.e.state.Channel(p.clock)
	if !p.started {
		return p.locate(ctx, ch)
	}
	if ch != nil {
		for i := ch.SearchGE(p.cur.Pointer.Last); ; i++ {
			r, ok := ch.At(i)
			if !ok {
				break
			}
			if holds(r.Pointer, p.next) {
				p.cur = refOf(r)
				return nil
			}
			if r.Pointer.First > p.cur.Pointer.Last {
				p.cur, p.next = refOf(r), r.Pointer.Alignment
				return nil
			}
		}
	}
	p.stop(index.NewDiscontinuousOffsetError(p.placed, p.placed))
	return nil
}

// stop places no later sample on a stamp. It records err for a stored writer, whose
// commits then fail, since its samples need stored stamps.
func (p *placer) stop(err error) {
	p.stopped = true
	if p.stored {
		p.err = err
	}
}

// locate places the first sample on the stored stamp of ch that equals start.
func (p *placer) locate(ctx context.Context, ch *state.Channel) error {
	if ch != nil {
		for i := ch.SearchGE(p.start); ; i++ {
			r, ok := ch.At(i)
			if !ok || r.Pointer.First > p.start {
				break
			}
			ref := refOf(r)
			k, stamp, err := p.e.searchStamps(ctx, p.clock, ref, p.start)
			if err != nil {
				return err
			}
			if stamp == p.start {
				p.cur, p.started = ref, true
				p.next = r.Pointer.Alignment.AddSamples(uint32(k))
				return nil
			}
		}
	}
	p.stop(index.NewDiscontinuousStampError(p.start))
	return nil
}

// unstoredAt returns the alignment of the next k samples with no stored stamp, in a
// number of data that is not stored. It takes a new number when k samples would pass
// the 2^32 - 1 samples of one, as stretch does.
func (p *placer) unstoredAt(k uint32) (telem.Alignment, error) {
	if p.unstored == 0 || uint64(p.unstamped)+uint64(k) > math.MaxUint32 {
		a, err := p.e.unstored.Next()
		if err != nil {
			return 0, err
		}
		p.unstored, p.unstamped = a.DomainIndex(), 0
	}
	a := telem.NewAlignment(p.unstored, p.unstamped)
	p.unstamped += k
	return a, nil
}

// searchStamps returns the index in ref's pointer of the first stamp of clock at or
// after at, and that stamp.
func (e *engine) searchStamps(
	ctx context.Context,
	clock ChannelKey,
	ref state.Ref,
	at telem.TimeStamp,
) (int, telem.TimeStamp, error) {
	rd := e.segmentReader()
	defer e.giveSegmentReader(rd)
	sr := e.openStamps(rd, clock, &state.Edge{Ref: ref, Stamps: []state.Ref{ref}})
	k, stamp, err := sr.search(at, false)
	return k, stamp, errors.Join(err, sr.close(), ctx.Err())
}

// stampEnds returns the stamps of clock of the first and last of the n samples from
// alignment a, whose stamps lie at or after from. It returns an error that wraps
// index.ErrDiscontinuous when the visible pointers of clock lack one of them.
func (e *engine) stampEnds(
	clock ChannelKey,
	a telem.Alignment,
	n uint32,
	from telem.TimeStamp,
) (first, last telem.TimeStamp, err error) {
	edge := &state.Edge{
		Pointer: state.Pointer{Alignment: a, Samples: n},
	}
	// need is the alignment of the first sample that no pointer in edge holds yet. The
	// pointers must touch, from a to the last sample.
	need, end := a, a.AddSamples(n)
	if ch := e.state.Channel(clock); ch != nil {
		for i := ch.SearchGE(from); need < end; i++ {
			r, ok := ch.At(i)
			if !ok {
				break
			}
			p := r.Pointer
			if p.Alignment.DomainIndex() != a.DomainIndex() ||
				p.Alignment.AddSamples(p.Samples) <= need {
				continue
			}
			if !holds(p, need) {
				break
			}
			edge.Stamps = append(edge.Stamps, refOf(r))
			need = p.Alignment.AddSamples(p.Samples)
		}
	}
	covered := need >= end
	if !covered {
		return 0, 0, index.NewDiscontinuousOffsetError(int64(n), 0)
	}
	rd := e.segmentReader()
	defer e.giveSegmentReader(rd)
	sr := e.openStamps(rd, clock, edge)
	first, err = sr.at(0)
	if err == nil {
		last, err = sr.at(int(n) - 1)
	}
	return first, last, errors.Join(err, sr.close())
}

// writeData writes the n samples of each series of fr, from a writer that does not
// write its clock, on the stored stamps of the clock, except the keys for which skip
// returns true. Each piece of a series that lies on one run of stamps streams as its
// own series with the alignment of its first stamp. The samples with no stored stamp
// stream with one alignment number of data that is not stored, and are never stored.
func (w *logWriter) writeData(
	ctx context.Context,
	fr Frame,
	n uint32,
	skip func(ChannelKey) bool,
) (Frame, bool, error) {
	pieces, err := w.stamps.place(ctx, n)
	if err != nil {
		return fr, false, err
	}
	keys, whole := fr.RawKeys(), w.cut(fr, skip)
	count := len(keys)
	split := func(j, i, to int, a telem.Alignment) {
		s := whole[i]
		s.Data, s.Alignment = s.Data[w.cuts[i]:to], a
		if j == 0 {
			fr.SetRawSeriesAt(i, s)
		} else {
			fr = fr.Append(keys[i], s)
		}
		w.cuts[i] = to
	}
	left := n
	for j, p := range pieces {
		left -= p.samples
		for i := range count {
			if w.cuts[i] < 0 {
				continue
			}
			lk, s := w.byKey[keys[i]], whole[i]
			to := w.cuts[i] + sampleBytes(s, w.cuts[i], p.samples)
			w.track(lk, p.alignment, p.samples, 0, 0, p.from)
			if !w.unstored {
				if err = w.append(ctx, lk, s.Data[w.cuts[i]:to]); err != nil {
					w.putBack()
					return fr, false, err
				}
			}
			split(j, i, to, p.alignment)
		}
		w.samples += p.samples
	}
	if left > 0 {
		a, err := w.stamps.unstoredAt(left)
		if err != nil {
			return fr, false, err
		}
		for i := range count {
			if w.cuts[i] >= 0 {
				split(len(pieces), i, len(whole[i].Data), a)
			}
		}
	}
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

// stampBatch reads the first and last stamps of each range of the keys of batch, for a
// writer that does not write its clock, and sets end to the last of them. Ranges of
// several keys with the same samples read their stamps once. An unstored writer skips a
// range whose stamps the clock no longer holds, as it stores nothing that needs them.
func (w *logWriter) stampBatch() error {
	if w.stamps == nil {
		return nil
	}
	read := w.read[:0]
	for _, lk := range w.batch {
		for i := range lk.ranges {
			r := &lk.ranges[i]
			j := slices.IndexFunc(read, func(o keyRange) bool {
				return o.alignment == r.alignment && o.samples == r.samples
			})
			if j < 0 {
				first, last, err := w.e.stampEnds(
					w.clock,
					r.alignment,
					r.samples,
					r.from,
				)
				if err != nil && w.unstored && errors.Is(err, index.ErrDiscontinuous) {
					continue
				}
				if err != nil {
					w.read = read
					return err
				}
				read = append(read, keyRange{
					alignment: r.alignment,
					samples:   r.samples,
					first:     first,
					last:      last,
				})
				j = len(read) - 1
				w.end = max(w.end, last)
			}
			r.first, r.last = read[j].first, read[j].last
		}
	}
	w.read = read
	return nil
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
