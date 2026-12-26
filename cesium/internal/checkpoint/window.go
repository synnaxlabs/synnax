// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint

import (
	"cmp"
	"slices"
	"sort"

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
)

// Window holds the live records of a key in the parts that a range of stamps reaches,
// and those with the nearest pointer on each side of the range. With the Channel that
// it came from, it gives a Merge each pointer of the key in the range, without another
// read of a part. A Window never changes.
type Window struct {
	// sources are in rising order of their first stamps.
	sources []source
	// clocks holds the clocks that the records name, in rising order.
	clocks []uint32
	// variable is true when a record is of a variable type.
	variable bool
	// first and last are the stamps from which and to which the sources hold every
	// pointer that a lookup can find.
	first, last telem.TimeStamp
	// parts, oldest, newest, and kills are those of the Channel of the window.
	parts          []state.Part
	oldest, newest uint64
	kills          []state.Kill
}

// source is the live records of the key of a window in one part.
type source struct {
	ch *state.Channel
	// first is the First of the first pointer of ch, and reach the highest Last of ch
	// and of the sources before it.
	first, reach telem.TimeStamp
}

// Clocks returns the clocks that the records of w name, in rising order. The caller
// must not change them.
func (w *Window) Clocks() []uint32 { return w.clocks }

// Variable reports whether a record of w is of a variable type.
func (w *Window) Variable() bool { return w.variable }

// Serves reports whether w is also the window of ch, a Channel of the key of w, for the
// stamps from first to last. A commit to the key changes no record that a part holds,
// so w serves the Channel after it.
func (w *Window) Serves(ch *state.Channel, first, last telem.TimeStamp) bool {
	return w.first <= first && last <= w.last &&
		w.oldest == ch.Oldest && w.newest == ch.Newest &&
		sameParts(w.parts, ch.Parts) && slices.Equal(w.kills, ch.Kills)
}

// sameParts reports whether a and b are the parts of one head, whose array every
// Channel that names them shares.
func sameParts(a, b []state.Part) bool {
	return len(a) == len(b) && len(a) > 0 && &a[0] == &b[0]
}

// partOrder is the parts of a head in three orders.
type partOrder struct {
	// parts are the parts as the head names them, which also keeps their array, so no
	// other head gets its address.
	parts []state.Part
	// size counts the head array and its dead marks that a window keeps alive.
	size int
	// available is the cache budget after the order of this head.
	available int
	// refs holds the part at each position of parts.
	refs []part
	// byFirst and byLast hold the positions of refs in rising order of First and Last.
	byFirst, byLast []int
}

func newOrder(parts []state.Part, refs []part) *partOrder {
	o := &partOrder{
		parts:   parts,
		size:    32 * cap(parts),
		refs:    refs,
		byFirst: make([]int, len(refs)),
		byLast:  make([]int, len(refs)),
	}
	for i, hp := range parts {
		o.size += cap(hp.Dead)
		o.byFirst[i], o.byLast[i] = i, i
	}
	slices.SortFunc(o.byFirst, func(a, b int) int {
		return cmp.Compare(o.refs[a].First, o.refs[b].First)
	})
	slices.SortFunc(o.byLast, func(a, b int) int {
		return cmp.Compare(o.refs[a].Last, o.refs[b].Last)
	})
	return o
}

// A reader can still hold a previous head. Its order stays private to the read.
func (c *Cache) orderOf(parts []state.Part) (*partOrder, error) {
	s := c.shardOf(0)
	s.mu.Lock()
	o := s.mu.order
	s.mu.Unlock()
	if o != nil && sameParts(o.parts, parts) {
		return o, nil
	}
	refs := make([]part, len(parts))
	for i, hp := range parts {
		p, ok := c.named(hp.ID)
		if !ok {
			return nil, errUnnamed(hp.ID)
		}
		refs[i] = p.part
	}
	return newOrder(parts, refs), nil
}

func (c *Cache) cachedWindow(k cacheKey, ch *state.Channel) *Window {
	s := c.shardOf(0)
	s.mu.Lock()
	o := s.mu.order
	e, hit := s.mu.entries.Get(k)
	s.mu.Unlock()
	if hit && o != nil && sameParts(o.parts, ch.Parts) &&
		e.window.Serves(ch, k.first, k.last) {
		return e.window
	}
	return nil
}

// Window returns the Window of ch, a Channel with a part range, for the stamps from
// first to last. It reads only the parts that the range reaches, and on each side of
// the range only those that can hold a pointer nearer than the ones it found. It
// returns the errors of Reaching.
func (c *Cache) Window(
	ch *state.Channel,
	first, last telem.TimeStamp,
) (*Window, error) {
	k := cacheKey{key: ch.Key, first: first, last: last}
	if w := c.cachedWindow(k, ch); w != nil {
		return w, nil
	}
	lo, hi, err := rangeOf(ch.Key, ch.Parts, ch.Oldest, ch.Newest)
	if err != nil {
		return nil, err
	}
	o, err := c.orderOf(ch.Parts)
	if err != nil {
		return nil, err
	}
	w, kills := newWindow(ch), latestKills(ch.Kills)
	// take adds the live records of part i of o to w.
	take := func(i int) error {
		src, err := c.liveRecords(o, i, ch.Key, kills)
		if err == nil && src != nil {
			w.add(src, first, last)
		}
		return err
	}
	for i := lo; i < hi; i++ {
		if o.refs[i].First > last || o.refs[i].Last < first {
			continue
		}
		if err = take(i); err != nil {
			return nil, err
		}
	}
	for _, i := range slices.Backward(o.byLast) {
		if o.refs[i].Last >= first || i < lo || i >= hi {
			continue
		}
		if o.refs[i].Last < w.first {
			break
		}
		if err = take(i); err != nil {
			return nil, err
		}
	}
	for _, i := range o.byFirst {
		if o.refs[i].First <= last || i < lo || i >= hi {
			continue
		}
		if o.refs[i].First > w.last {
			break
		}
		if err = take(i); err != nil {
			return nil, err
		}
	}
	w.finish()
	c.put(k, cacheEntry{window: w}, w.size(o.size))
	return w, nil
}

func newWindow(ch *state.Channel) *Window {
	return &Window{
		first:  telem.TimeStampMin,
		last:   telem.TimeStampMax,
		parts:  ch.Parts,
		oldest: ch.Oldest,
		newest: ch.Newest,
		kills:  slices.Clone(ch.Kills),
	}
}

func (w *Window) size(headSize int) int {
	// A window can outlive each source in the cache. Charge it for those records too.
	size := 256 + headSize + 24*cap(w.kills) + 24*cap(w.sources) + 4*cap(w.clocks)
	for _, src := range w.sources {
		size += channelSize(src.ch)
	}
	return size
}

// add adds src, the live records of a part, to w, the window of the stamps from first
// to last. It narrows w to the nearest pointers of src on each side of them.
func (w *Window) add(src *state.Channel, first, last telem.TimeStamp) {
	if r, ok := src.At(src.SearchGE(first) - 1); ok {
		w.first = max(w.first, r.Pointer.Last+1)
	}
	if r, ok := src.At(src.After(last)); ok {
		w.last = min(w.last, r.Pointer.First-1)
	}
	r, _ := src.At(0)
	w.sources = append(w.sources, source{ch: src, first: r.Pointer.First})
	w.variable = w.variable || src.Variable()
	if w.clocks == nil {
		// Clip has an insert make a new array.
		w.clocks = slices.Clip(src.Clocks())
		return
	}
	for _, clock := range src.Clocks() {
		if i, ok := slices.BinarySearch(w.clocks, clock); !ok {
			w.clocks = slices.Insert(w.clocks, i, clock)
		}
	}
}

// finish orders the sources of w.
func (w *Window) finish() {
	slices.SortFunc(
		w.sources,
		func(a, b source) int { return cmp.Compare(a.first, b.first) },
	)
	reach := telem.TimeStampMin
	for i := range w.sources {
		reach = max(reach, w.sources[i].ch.Last())
		w.sources[i].reach = reach
	}
}

// liveRecords builds the order of the surviving records of one key in one part.
func (c *Cache) liveRecords(
	o *partOrder,
	i int,
	key uint32,
	kills map[killTarget]state.Kill,
) (*state.Channel, error) {
	p, dead := o.refs[i], o.parts[i].Dead
	e, _, err := c.records(p.ID, key, false)
	if err != nil {
		return nil, err
	}
	segs := e.segs
	if len(dead) > 0 || len(kills) > 0 {
		segs = make([]state.Segment, 0, len(e.segs))
		for j, seg := range e.segs {
			if live(dead, e.first+j, e.generation, key, seg.ID, kills) {
				segs = append(segs, seg)
			}
		}
	}
	src := state.NewChannel(key, segs...)
	if _, ok := src.At(0); !ok {
		return nil, nil
	}
	return src, nil
}

// Merge is the pointers of a key in time order: those of Channel, and those of the
// parts that Window holds, or of none when Window is nil. The pointers of a key share
// no stamp, so a segment that both hold gives two equal pointers, and a Merge takes the
// one of Channel. A lookup is right inside the range of stamps of Window.
type Merge struct {
	Channel *state.Channel
	Window  *Window
}

// SeekGE returns the first pointer of m whose Last is at or after t, and false when
// there is none.
func (m Merge) SeekGE(t telem.TimeStamp) (state.Range, bool) {
	prev, ok := m.atOrBefore(t)
	if ok && prev.Pointer.Last >= t {
		return m.start(prev), true
	}
	next, found := m.after(t)
	if !found {
		return state.Range{}, false
	}
	next.Start = next.Pointer.First
	if ok {
		next.Start = next.Pointer.StartAfter(prev.Pointer)
	}
	return next, true
}

// SeekLE returns the last pointer of m whose time range starts at or before t, and
// false when there is none.
func (m Merge) SeekLE(t telem.TimeStamp) (state.Range, bool) {
	prev, ok := m.atOrBefore(t)
	if !ok {
		return state.Range{}, false
	}
	if prev.Pointer.Last < t {
		if next, found := m.after(t); found {
			next.Start = next.Pointer.StartAfter(prev.Pointer)
			if next.Start <= t {
				return next, true
			}
		}
	}
	return m.start(prev), true
}

// Next returns the pointer of m after r, which m returned, and false when r is the
// last.
func (m Merge) Next(r state.Range) (state.Range, bool) {
	next, ok := m.after(r.Pointer.First)
	if ok {
		next.Start = next.Pointer.StartAfter(r.Pointer)
	}
	return next, ok
}

// Prev returns the pointer of m before r, which m returned, and false when r is the
// first.
func (m Merge) Prev(r state.Range) (state.Range, bool) {
	prev, ok := m.before(r)
	if !ok {
		return state.Range{}, false
	}
	return m.start(prev), true
}

// start returns r with the Start that the pointer of m before it gives.
func (m Merge) start(r state.Range) state.Range {
	r.Start = r.Pointer.First
	if prev, ok := m.before(r); ok {
		r.Start = r.Pointer.StartAfter(prev.Pointer)
	}
	return r
}

// before returns the pointer of m before r, with no Start of use.
func (m Merge) before(r state.Range) (state.Range, bool) {
	if r.Pointer.First == telem.TimeStampMin {
		return state.Range{}, false
	}
	return m.atOrBefore(r.Pointer.First - 1)
}

// atOrBefore returns the last pointer of m whose First is at or before t, with no Start
// of use, and false when there is none.
func (m Merge) atOrBefore(t telem.TimeStamp) (state.Range, bool) {
	best, ok := m.Channel.At(m.Channel.After(t) - 1)
	if m.Window == nil {
		return best, ok
	}
	for _, src := range slices.Backward(m.Window.started(t)) {
		// No pointer of src or of a source before it starts after best ends.
		if ok && src.reach <= best.Pointer.Last {
			break
		}
		r, _ := src.ch.At(src.ch.After(t) - 1)
		if !ok || r.Pointer.First > best.Pointer.First {
			best, ok = r, true
		}
	}
	return best, ok
}

// after returns the first pointer of m whose First is after t, with no Start of use,
// and false when there is none.
func (m Merge) after(t telem.TimeStamp) (state.Range, bool) {
	best, ok := m.Channel.At(m.Channel.After(t))
	if m.Window == nil {
		return best, ok
	}
	started := m.Window.started(t)
	if n := len(started); n < len(m.Window.sources) {
		src := m.Window.sources[n]
		if !ok || src.first < best.Pointer.First {
			best, ok = src.ch.At(0)
		}
	}
	for _, src := range slices.Backward(started) {
		if src.reach <= t {
			break
		}
		r, found := src.ch.At(src.ch.After(t))
		if found && (!ok || r.Pointer.First < best.Pointer.First) {
			best, ok = r, true
		}
	}
	return best, ok
}

// started returns the sources of w whose first pointer starts at or before t.
func (w *Window) started(t telem.TimeStamp) []source {
	return w.sources[:sort.Search(
		len(w.sources),
		func(i int) bool { return w.sources[i].first > t },
	)]
}
