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
	"io"
	"slices"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/telem"
)

// logView holds the Channels of a home clock, of the keys of a read on it, and of every
// other clock that the segments of those keys name, for one read. It loads them from
// one request of the state's owner, at the first seek of each step of the read in which
// the state published. A load guesses the clocks of the last load, and loads again when
// a key names another. A key that a load drops keeps its last Channel for the rest of
// the read, and so does every key once a load drops a clock or cuts its stamps, since
// the keys take their stamps from the clocks. The cover of the engine keeps the
// segments of a kept Channel until the read closes.
//
// Of a key that parts hold, a load reads only the records that the read can reach:
// those in the bounds for a data key, and for a clock also those back to the start of a
// range of a data key that the bounds cut, since a lookup counts the samples from
// there. A step of a cursor reads no part.
type logView struct {
	e   *engine
	ins alamos.Instrumentation
	// keys holds the home clock, each key of the read on it, and then each clock of
	// extra, and chs their Channels. next is the array that the next load fills. live
	// counts the keys that do not keep their last Channel, whose Channels came from the
	// load of cur.
	keys   []ChannelKey
	chs    []viewKey
	next   []*state.Channel
	live   int
	cur    uint64
	loaded bool
	fresh  bool
	// bounds are the bounds of the data cursors, and reach the stamps that the clocks
	// must hold: the bounds, and from the start of each range of a data key that a load
	// found at their start. It shrinks only with new bounds, since a cursor can hold an
	// older load. Each End is exclusive.
	bounds, reach telem.TimeRange
	// A bounds change or a retry can require another load at the same count.
	moved bool
	// loads holds the registered count of each load whose Channels a key or a data
	// cursor uses, with its uses. The view unregisters a count after its last use.
	loads []viewLoad
	// readers counts the data cursors of the view. The Close of the last releases every
	// use.
	readers int
	// extra holds each clock after the home clock that a load found.
	extra []*viewClock
	// lost holds the clocks that cannot time a key after a failed freeze.
	lost   map[int][]uint32
	failed bool
	// The arrays back keys, chs, and next for a clock and one key, and loads for two
	// loads, so a view that fits allocates none of them. A view must not be copied.
	keyArr  [2]ChannelKey
	chArr   [2]viewKey
	nextArr [2]*state.Channel
	loadArr [2]viewLoad
}

// viewKey is the Channel of a key of a view, and the Window of the parts that hold the
// key, or nil when none does.
type viewKey struct {
	ch  *state.Channel
	win *checkpoint.Window
	// A frozen key keeps ch. A failed freeze keeps its registration until a retry or
	// Close.
	frozen bool
	fault  *partFault
}

type partFault struct {
	err error
	// A failed freeze keeps the old registration and the clocks it already held.
	count  uint64
	clocks []uint32
}

// merge returns the pointers of k in time order.
func (k viewKey) merge() checkpoint.Merge {
	return checkpoint.Merge{Channel: k.ch, Window: k.win}
}

// viewLoad is the registered count of a load of a view, and the uses of its Channels.
type viewLoad struct {
	count uint64
	uses  int
}

// viewClock is a clock of a view after its home clock: the source of its key, and its
// index.
type viewClock struct {
	src logSource
	idx index.Domain
}

// init sets up v for e with clock as its home clock. v must be zero.
func (v *logView) init(e *engine, ins alamos.Instrumentation, clock ChannelKey) {
	v.e, v.ins = e, ins
	v.keys, v.chs, v.next = v.keyArr[:0], v.chArr[:0], v.nextArr[:0]
	v.loads = v.loadArr[:0]
	v.add(clock)
}

// add adds key to the keys of v, and returns its index. A data key must come before the
// first load, since the clocks that a load adds follow the data keys.
func (v *logView) add(key ChannelKey) int {
	v.keys = append(v.keys, key)
	v.chs = append(v.chs, viewKey{})
	v.live++
	return len(v.keys) - 1
}

// isClock reports whether key i of v is its home clock or a clock of extra.
func (v *logView) isClock(i int) bool {
	return i == 0 || i >= len(v.keys)-len(v.extra)
}

// bound sets the bounds of the data cursors of v, which all get the same ones. The next
// seek loads again when the last load read only the parts that the last bounds reach.
func (v *logView) bound(bounds telem.TimeRange) {
	if bounds = bounds.MakeValid(); bounds == v.bounds {
		return
	}
	v.bounds, v.reach = bounds, bounds
	if slices.ContainsFunc(v.chs, func(k viewKey) bool { return k.win != nil }) {
		v.fresh, v.moved = false, true
	}
}

// key returns key i of v in the load of the step. For a key that loads on, it also
// returns the registered count of that load, and true.
func (v *logView) key(i int) (viewKey, uint64, bool) {
	v.load()
	if !v.loaded || v.chs[i].frozen {
		return v.chs[i], 0, false
	}
	return v.chs[i], v.cur, true
}

// load loads the live keys of v again when the step is new and the state published
// since the count that the last load registered, or when the bounds moved. It registers
// the count of the load first, as register says.
func (v *logView) load() {
	if v.fresh || (v.loaded && v.live == 0 && !v.moved) {
		return
	}
	v.fresh = true
	if v.loaded && !v.moved && v.e.state.Count() == v.cur {
		return
	}
	v.moved = false
	count := v.e.register()
	original := len(v.keys)
	var transferred []uint64
	for {
		v.next = slices.Grow(v.next[:0], len(v.keys))[:len(v.keys)]
		loaded := v.e.state.Load(v.keys, v.next)
		if invariants.Enabled && count > loaded {
			panic(errors.Newf("cesium: a read registered %d, above its load at %d",
				count, loaded))
		}
		if !v.loaded && v.outside() {
			v.e.unregister(count)
			return
		}
		// The keys freeze first, so the reach covers the ranges of a key that freezes.
		transferred = v.freeze(transferred)
		v.readParts()
		if !v.addClocks() {
			break
		}
	}
	v.settle(original)
	// A frozen key can name a clock in a later pass. Its registration prevents reuse
	// of the clock key until settlement.
	for _, old := range transferred {
		v.release(old, 1)
	}
	if v.live == 0 {
		v.e.unregister(count)
		return
	}
	previous := 0
	for i := range v.chs {
		v.chs[i] = v.given(i)
		if v.loaded && i < original && !v.chs[i].frozen {
			previous++
		}
	}
	if v.use(count, v.live) {
		// The view already holds this count. Drop only the extra registration.
		v.e.unregister(count)
	}
	if previous > 0 {
		v.release(v.cur, previous)
	}
	v.cur, v.loaded = count, true
}

// Before the first load, the published order can prove a miss without reading parts.
// Leave the view unloaded so wider bounds still check the parts. This holds only while
// the state keeps a copy of each part record.
func (v *logView) outside() bool {
	parted := false
	for _, ch := range v.next {
		if ch != nil && ch.Oldest != 0 {
			parted = true
			break
		}
	}
	if !parted {
		return false
	}
	for _, ch := range v.next[1 : len(v.keys)-len(v.extra)] {
		if ch == nil {
			continue
		}
		r, ok := ch.At(ch.SearchGE(v.bounds.Start))
		if ok && r.TimeRange().OverlapsWith(v.bounds) {
			return false
		}
	}
	return true
}

// given returns key i as the load in next gives it: with its last Channel when it is
// frozen, and the one in next otherwise.
func (v *logView) given(i int) viewKey {
	k := v.chs[i]
	if !k.frozen {
		k.ch = v.next[i]
	}
	return k
}

// readParts sets the Window of each key that parts hold for the load in next, read
// through the part cache while the load is registered, so the parts stay. The window of
// a clock covers the reach, which first grows over the first ranges of the data keys.
func (v *logView) readParts() {
	parted := false
	for i := range v.next {
		if v.isClock(i) {
			parted = parted || v.inParts(i)
		} else {
			v.window(i, v.bounds)
		}
	}
	if parted {
		v.growReach()
	}
	for i := range v.next {
		if v.isClock(i) {
			v.window(i, v.reach)
		}
	}
}

// growReach moves the start of the reach back to the start of each range of a data key
// that the start of the bounds cuts.
func (v *logView) growReach() {
	for i := range v.next {
		k := v.given(i)
		if v.isClock(i) || k.ch == nil || k.fault != nil {
			continue
		}
		if r, ok := k.merge().SeekGE(v.bounds.Start); ok {
			v.reach.Start = min(v.reach.Start, r.Start)
		}
	}
}

// inParts reports whether a part holds records of the Channel of key i in next, which
// the key takes.
func (v *logView) inParts(i int) bool {
	return !v.chs[i].frozen && v.next[i] != nil && v.next[i].Oldest != 0
}

// window sets the Window of key i for its Channel in next and the stamps of tr, or nil
// when no part holds the key. It keeps the Window that serves them.
func (v *logView) window(i int, tr telem.TimeRange) {
	k := &v.chs[i]
	if !v.inParts(i) || k.fault != nil {
		k.win = nil
		return
	}
	ch := v.next[i]
	last := tr.End
	if tr.Start < last {
		last--
	}
	if k.win == nil || !k.win.Serves(ch, tr.Start, last) {
		w, err := v.e.ckpt.Cache().Window(ch, tr.Start, last)
		if err != nil {
			k.win, k.fault = nil, &partFault{err: err}
			v.failed = true
			return
		}
		k.win = w
	}
	if invariants.Enabled {
		// The state still holds a copy of each record that a part holds. The read does
		// without them here, so each spec shows that the parts alone are enough.
		v.next[i] = ch.WithRecords(nil)
		checkWindow(ch, v.given(i).merge(), tr)
	}
}

// checkWindow panics when m does not give the ranges of ch that overlap tr.
func checkWindow(ch *state.Channel, m checkpoint.Merge, tr telem.TimeRange) {
	got, gotOK := m.SeekGE(tr.Start)
	for i := ch.SearchGE(tr.Start); ; i++ {
		want, wantOK := ch.At(i)
		gotOK = gotOK && got.Start < tr.End
		wantOK = wantOK && want.Start < tr.End
		if !gotOK && !wantOK {
			return
		}
		if gotOK != wantOK || got.Segment.ID != want.Segment.ID ||
			got.Pointer != want.Pointer || got.Start != want.Start {
			panic(errors.Newf(
				"cesium: the parts of key %d give the range %+v (%t), not %+v (%t)",
				ch.Key,
				got,
				gotOK,
				want,
				wantOK,
			))
		}
		got, gotOK = m.Next(got)
	}
}

// addClocks adds to v each clock that a data key names and v does not hold, and reports
// whether it added one, so the load must fill next again.
func (v *logView) addClocks() bool {
	n := len(v.keys)
	for i := range v.next {
		k := v.given(i)
		if v.isClock(i) || k.ch == nil || k.fault != nil {
			continue
		}
		v.addNamed(k.ch.Clocks())
		if k.win != nil {
			v.addNamed(k.win.Clocks())
		}
	}
	return len(v.keys) > n
}

// A clock first found in this load has no use of the previous registration.
func (v *logView) addNamed(clocks []uint32) {
	for _, clock := range clocks {
		if v.holds(clock) {
			continue
		}
		x := &viewClock{}
		x.src = logSource{view: v, nth: v.add(clock), clock: true}
		x.idx = index.Domain{
			Instrumentation: v.ins,
			DB:              &x.src,
			Channel:         clockChannel(clock),
		}
		v.extra = append(v.extra, x)
	}
}

// clockChannel returns the index channel of clock. It builds the channel from the key,
// since a data channel stays readable after Open skips its index or a Delete takes it.
func clockChannel(clock ChannelKey) Channel {
	return Channel{Key: clock, IsIndex: true, Index: clock, DataType: telem.TimestampT}
}

// holds reports whether clock is the home clock of v or a clock of extra.
func (v *logView) holds(clock ChannelKey) bool {
	if v.keys[0] == clock {
		return true
	}
	for _, x := range v.extra {
		if v.keys[x.src.nth] == clock {
			return true
		}
	}
	return false
}

// cut reports whether the load in next drops a clock of v or cuts its stamps.
func (v *logView) cut() bool {
	for i, next := range v.next {
		last := v.chs[i].ch
		if v.isClock(i) && last != nil && (next == nil || next.Cuts != last.Cuts) {
			return true
		}
	}
	return false
}

// freeze freezes each live key that the load in next drops, and every live key when the
// load drops a clock or cuts its stamps. It leaves the keys that have no Channel yet to
// settle. It appends to transferred the count of each key that it froze with its
// records, for load to release.
func (v *logView) freeze(transferred []uint64) []uint64 {
	cut := v.cut()
	for i, next := range v.next {
		k := v.chs[i]
		count := v.cur
		if k.frozen {
			if k.fault == nil || k.fault.err != nil {
				continue
			}
			count = k.fault.count
		} else {
			if k.ch == nil || (!cut && next != nil) {
				continue
			}
			v.live--
			if k.fault != nil {
				v.pin(k.fault, count)
				v.chs[i].frozen = true
				continue
			}
		}
		if v.hold(i, k.ch, count) {
			transferred = append(transferred, count)
		}
	}
	return transferred
}

// settle freezes the live keys without a Channel that cannot load on, once next holds
// every clock that a frozen key names. A clock that a frozen key names and that no cut
// ever reached holds in next every stamp that the key takes from it, so it loads on.
// Another such clock may have lost stamps, so it freezes with none, and a read of the
// ranges that it times fails.
func (v *logView) settle(original int) {
	if v.live == len(v.keys) {
		return
	}
	cut := v.cut()
	for i, next := range v.next {
		if k := v.chs[i]; k.frozen || k.ch != nil {
			continue
		}
		named := v.timesFrozen(i)
		if named && next != nil && next.Cuts == 0 {
			continue
		}
		if named || cut {
			v.chs[i] = viewKey{frozen: true}
			v.live--
			if i < original {
				v.release(v.cur, 1)
			}
		}
	}
}

// timesFrozen reports whether key i is a clock that a frozen data key names.
func (v *logView) timesFrozen(i int) bool {
	if !v.isClock(i) {
		return false
	}
	for j, k := range v.chs {
		if !v.isClock(j) && k.frozen && k.ch != nil && k.fault == nil &&
			slices.Contains(k.ch.Clocks(), v.keys[i]) {
			return true
		}
	}
	return false
}

func (v *logView) pin(f *partFault, count uint64) {
	f.count = count
	for i, k := range v.chs {
		if v.isClock(i) && k.ch != nil {
			f.clocks = append(f.clocks, v.keys[i])
		}
	}
}

// A sibling can adopt another clock while the freeze waits. After a cut that clock
// might give the same sample count and different stamps.
func (v *logView) checkClocks(i int, ch *state.Channel, f *partFault) {
	for j, k := range v.chs {
		if !v.isClock(j) || k.ch == nil || k.ch.Cuts == 0 {
			continue
		}
		clock := v.keys[j]
		if !slices.Contains(f.clocks, clock) && slices.Contains(ch.Clocks(), clock) {
			if v.lost == nil {
				v.lost = make(map[int][]uint32)
			}
			v.lost[i] = append(v.lost[i], clock)
		}
	}
}

// hold freezes key i with every record of ch, and reports whether it could read them. A
// frozen key needs all records for a wider seek. A failed load keeps the original
// registration across switches for a retry.
func (v *logView) hold(i int, ch *state.Channel, count uint64) bool {
	if ch.Oldest != 0 {
		records, err := v.e.ckpt.Cache().Range(
			ch.Key,
			ch.Parts,
			ch.Oldest,
			ch.Newest,
			ch.Kills,
		)
		if err != nil {
			f := v.chs[i].fault
			if f == nil {
				f = &partFault{}
				v.pin(f, count)
			}
			f.err = err
			v.chs[i] = viewKey{ch: ch, frozen: true, fault: f}
			v.failed = true
			return false
		}
		ch = ch.WithRecords(records)
		if f := v.chs[i].fault; f != nil && !v.isClock(i) {
			v.checkClocks(i, ch, f)
		}
	}
	v.e.hold(ch)
	v.chs[i] = viewKey{ch: ch, frozen: true}
	return true
}

// use adds n uses of count and reports whether the view already held it.
func (v *logView) use(count uint64, n int) bool {
	for i := range v.loads {
		if v.loads[i].count == count {
			v.loads[i].uses += n
			return true
		}
	}
	v.loads = append(v.loads, viewLoad{count: count, uses: n})
	return false
}

// release drops n uses of the load of count, and unregisters the count after its last
// use. It panics when v holds no use of count.
func (v *logView) release(count uint64, n int) {
	for i := range v.loads {
		if v.loads[i].count != count {
			continue
		}
		if v.loads[i].uses -= n; v.loads[i].uses == 0 {
			v.loads = slices.Delete(v.loads, i, i+1)
			v.e.unregister(count)
		}
		return
	}
	panic(errors.Newf("cesium: release of count %d, which the view does not use",
		count))
}

// A public seek or SetBounds retries failed reads once for the whole view, even at the
// same state count.
func (v *logView) reset(seek bool) {
	v.fresh = false
	if !seek || !v.failed {
		return
	}
	v.failed, v.moved = false, true
	for i := range v.chs {
		k := &v.chs[i]
		if k.frozen && k.fault != nil {
			k.fault.err = nil
		} else {
			k.fault = nil
		}
	}
}

// close drops a data cursor of v. The close of the last releases every use of v, and
// makes the next seek load v anew.
func (v *logView) close() {
	if v.readers--; v.readers > 0 {
		return
	}
	if v.loaded && v.live > 0 {
		v.release(v.cur, v.live)
	}
	for _, k := range v.chs {
		if !k.frozen {
			continue
		}
		if k.fault != nil {
			v.release(k.fault.count, 1)
		} else if k.ch != nil {
			v.e.unhold(k.ch)
		}
	}
	v.fresh, v.loaded, v.live = false, false, len(v.keys)
	v.moved, v.failed, v.lost = false, false, nil
	clear(v.chs)
}

// logSource opens the cursors of key nth of view on the pointer log layout, for one
// read. The source of a clock of view is that of its index.
type logSource struct {
	view *logView
	nth  int
	// clock is true when key nth is a clock of view, whose cursors the index lookups
	// open and close within one call, and false for a data key.
	clock bool
}

var _ domain.Source = (*logSource)(nil)

// OpenCursor implements domain.Source.
func (s *logSource) OpenCursor(cfg domain.IteratorConfig) domain.Cursor {
	if !s.clock {
		s.view.readers++
	}
	c, ok := s.view.e.cursors.Get().(*logCursor)
	if !ok {
		c = &logCursor{}
	}
	*c = logCursor{src: s}
	return domain.NewCursor(c, cfg.Bounds)
}

// logCursor moves over the pointers of one key in time order. Each seek loads the
// visible Channel of the key, which never changes once the state publishes it.
type logCursor struct {
	src    *logSource
	bounds telem.TimeRange
	// ch is the Channel that the last seek took from the view, or nil when it has none,
	// and win the Window of the parts that hold the key, or nil when none does.
	ch  *state.Channel
	win *checkpoint.Window
	// pos is the position of the last move in ch while win is nil, and noPosition
	// otherwise.
	pos   int
	valid bool
	// from is the registered count of the load that the Channel of a data cursor came
	// from, while counted is true. The cursor uses that load until its next seek or
	// Close, since another cursor can load the view again before then.
	counted bool
	from    uint64
	// cur is the range of the last valid move, which a failed Next or Prev keeps, as on
	// the old layout. A seek loads again, so one that finds no range leaves none.
	cur state.Range
	// rd is the segment reader that c lends to each of its range readers, so the block
	// that one range reader holds stays held for the next. It is nil until the first
	// checked OpenReader, and resets at Close. open counts the range readers that hold
	// it.
	rd   *segment.Reader
	open int
	// seeked is true from a seek of c until a step or the next OpenReader, so only the
	// first range reader after a seek may fill the block cache. A seek from no range,
	// or to a range more than one position away, sets it. Another seek keeps it as it
	// was, since the iterator moves each step of a fixed span with a seek.
	seeked bool
	// err stops moves after a failed part read until SetBounds clears it.
	err error
}

// noPosition is not beside any position that a seek finds.
const noPosition = -3

var _ domain.Ranges = (*logCursor)(nil)

// live panics in a build with invariants when c went back to the engine.
func (c *logCursor) live() {
	if invariants.Enabled && c.src == nil {
		panic("cesium: use of a pointer log cursor after its Close")
	}
}

// load loads the visible Channel of the key from the view. A data cursor moves its use
// to the load that the Channel came from.
func (c *logCursor) load() {
	// An empty read returns no samples, so it must not fail on a damaged part. An index
	// lookup of an empty range still needs its domain.
	if c.err != nil || (!c.src.clock && c.bounds.Start == c.bounds.End) {
		c.ch, c.win = nil, nil
		return
	}
	v, nth := c.src.view, c.src.nth
	k, from, counted := v.key(nth)
	if k.fault != nil {
		c.ch, c.win, c.err = nil, nil, k.fault.err
		return
	}
	if !c.src.clock && (counted != c.counted || from != c.from) {
		if counted {
			v.use(from, 1)
		}
		if c.counted {
			v.release(c.from, 1)
		}
		c.from, c.counted = from, counted
	}
	c.ch, c.win = k.ch, k.win
}

// at moves the cursor to position pos of ch.
func (c *logCursor) at(pos int) bool {
	var (
		r  state.Range
		ok bool
	)
	if c.ch != nil {
		r, ok = c.ch.At(pos)
	}
	if c.take(r, ok) {
		c.pos = pos
	}
	return c.valid
}

// take moves the cursor to r, which is valid when ok is true and r overlaps the bounds.
// A cursor that failed to read a part is never valid.
func (c *logCursor) take(r state.Range, ok bool) bool {
	c.valid = ok && c.err == nil && r.TimeRange().OverlapsWith(c.bounds)
	if c.valid {
		if lost := c.src.view.lost; lost != nil &&
			slices.Contains(lost[c.src.nth], r.Segment.Clock) {
			c.err, c.valid = index.ErrDiscontinuous, false
			return false
		}
		c.cur = r
	}
	return c.valid
}

// merge returns the pointers of the key in time order, while parts hold some of them.
func (c *logCursor) merge() checkpoint.Merge {
	return checkpoint.Merge{Channel: c.ch, Window: c.win}
}

// seek moves the cursor to position pos of the load that a seek just made. A seek that
// finds no range leaves the cursor at pos with no range, so it never offers a range
// outside its load.
func (c *logCursor) seek(pos int) bool {
	if !c.valid || pos < c.pos-1 || pos > c.pos+1 {
		c.seeked = true
	}
	if !c.at(pos) {
		c.pos, c.cur = pos, state.Range{}
	}
	return c.valid
}

// land moves the cursor to r, which a seek just found with its merge, or to no range
// when ok is false. It sets seeked as seek does.
func (c *logCursor) land(r state.Range, ok bool) bool {
	if !c.valid || !ok || !c.beside(r) {
		c.seeked = true
	}
	c.pos = noPosition
	if !c.take(r, ok) {
		c.cur = state.Range{}
	}
	return c.valid
}

// beside reports whether r is at most one range away from the current one.
func (c *logCursor) beside(r state.Range) bool {
	lower, upper := c.cur, r
	if lower.Pointer.First > upper.Pointer.First {
		lower, upper = upper, lower
	}
	if lower.Pointer.First == upper.Pointer.First {
		return true
	}
	next, ok := c.merge().Next(lower)
	return ok && next.Pointer.First == upper.Pointer.First
}

// SetBounds implements domain.Ranges.
func (c *logCursor) SetBounds(bounds telem.TimeRange) {
	c.live()
	c.bounds, c.valid, c.err = bounds, false, nil
	if !c.src.clock {
		c.src.view.bound(bounds)
	}
}

// SeekLE implements domain.Ranges.
func (c *logCursor) SeekLE(_ context.Context, stamp telem.TimeStamp) bool {
	c.live()
	if c.load(); c.ch == nil {
		return c.seek(-1)
	}
	if c.win != nil {
		return c.land(c.merge().SeekLE(stamp))
	}
	return c.seek(c.ch.SearchLE(stamp))
}

// SeekGE implements domain.Ranges.
func (c *logCursor) SeekGE(_ context.Context, stamp telem.TimeStamp) bool {
	c.live()
	if c.load(); c.ch == nil {
		return c.seek(0)
	}
	if c.win != nil {
		return c.land(c.merge().SeekGE(stamp))
	}
	return c.seek(c.ch.SearchGE(stamp))
}

// Next implements domain.Ranges.
func (c *logCursor) Next() bool {
	c.live()
	c.seeked = false
	if c.valid && c.win != nil {
		return c.take(c.merge().Next(c.cur))
	}
	return c.valid && c.at(c.pos+1)
}

// Prev implements domain.Ranges.
func (c *logCursor) Prev() bool {
	c.live()
	c.seeked = false
	if c.valid && c.win != nil {
		return c.take(c.merge().Prev(c.cur))
	}
	return c.valid && c.at(c.pos-1)
}

// Valid implements domain.Ranges.
func (c *logCursor) Valid() bool {
	c.live()
	return c.valid
}

// TimeRange implements domain.Ranges.
func (c *logCursor) TimeRange() telem.TimeRange {
	c.live()
	return c.cur.TimeRange()
}

// Alignment implements domain.Ranges.
func (c *logCursor) Alignment() telem.Alignment {
	c.live()
	return c.cur.Pointer.Alignment
}

// Clock implements domain.Ranges.
func (c *logCursor) Clock() uint32 {
	c.live()
	if c.cur.Segment == nil {
		return 0
	}
	return c.cur.Segment.Clock
}

// Size implements domain.Ranges.
func (c *logCursor) Size() telem.Size {
	c.live()
	return telem.Size(c.cur.Pointer.Length)
}

// Location implements domain.Ranges.
func (c *logCursor) Location() (domain.Location, bool) {
	c.live()
	if c.cur.Segment == nil {
		return domain.Location{}, false
	}
	return domain.Location{
		Segment: c.cur.Segment.ID,
		Offset:  c.cur.Pointer.Offset,
	}, true
}

// OpenReader implements domain.Ranges.
func (c *logCursor) OpenReader(context.Context) (domain.RangeReader, error) {
	c.live()
	r, e, key := c.cur, c.src.view.e, c.src.view.keys[c.src.nth]
	hs := e.readHandles(key, r.Segment.ID, r.Segment.File)
	h := hs.take(e.budget, e.dataFS(r.Segment.File))
	file, err := h.Hold()
	if err != nil {
		hs.give(h)
		return nil, err
	}
	lr, ok := e.readers.Get().(*logReader)
	if !ok {
		lr = &logReader{}
	}
	var lender *logCursor
	if e.readsChecked {
		if c.rd == nil {
			c.rd = e.segmentReader()
		}
		c.rd.UseCache(c.seeked)
		lender = c
		c.open++
	}
	c.seeked = false
	var own *segment.Reader
	if lender == nil && r.Segment.Version == segment.ProgressionVersion {
		own = e.decoder()
	}
	*lr = logReader{
		e:      e,
		lender: lender,
		own:    own,
		seg:    e.committed(key, *r.Segment),
		hs:     hs,
		h:      h,
		file:   file,
		offset: r.Pointer.Offset,
		size:   r.Pointer.Length,
	}
	return lr, nil
}

// Error implements domain.Ranges.
func (c *logCursor) Error() error {
	c.live()
	return c.err
}

// Close implements domain.Ranges. Each range reader of c must close before it. The
// Close of a data cursor releases its use of the view, and every use of the view after
// the last data cursor of the view. It gives c back to the engine, so c must not be
// used after it.
func (c *logCursor) Close() error {
	c.live()
	if invariants.Enabled && c.open > 0 {
		panic("cesium: close of a pointer log cursor with an open range reader")
	}
	s := c.src
	e := s.view.e
	e.giveSegmentReader(c.rd)
	if !s.clock {
		if c.counted {
			s.view.release(c.from, 1)
		}
		s.view.close()
	}
	err := c.err
	*c = logCursor{}
	e.cursors.Put(c)
	return err
}

// logReader reads the bytes of one pointer from its segment file, through a handle that
// no other read holds, which it holds open until Close. It registers nothing: the use
// of its cursor or its view keeps the segment for the call that opens and closes it.
// With read checks on, it checks each block that it reads.
type logReader struct {
	e *engine
	// lender is the cursor whose segment reader r reads through, or nil when reads are
	// not checked.
	lender *logCursor
	// own is the reader that r takes to decode a version 2 segment when lender is nil.
	own    *segment.Reader
	seg    segment.Committed
	hs     *segmentHandles
	h      *segment.Handle
	file   io.ReaderAt
	offset uint32
	size   uint32
}

var _ domain.RangeReader = (*logReader)(nil)

// ReadAt implements domain.RangeReader. A read past the end of the pointer returns the
// bytes before it with io.EOF. A segment file shorter than the pointer, or a block that
// fails its check on two reads, returns an error that wraps place.ErrCorrupt. A read of
// a version 2 segment decodes its stamps, so it must cover whole stamps.
func (r *logReader) ReadAt(p []byte, off int64) (int, error) {
	r.live()
	if off >= int64(r.size) {
		return 0, io.EOF
	}
	n := int(min(int64(len(p)), int64(r.size)-off))
	at := int64(r.offset) + off
	var err error
	if r.seg.Version == segment.ProgressionVersion {
		if at%stampSize != 0 || n%stampSize != 0 {
			return 0, errors.Newf("read of %d bytes at offset %d of a version 2 "+
				"segment holds no whole stamps", n, at)
		}
		err = r.reader().Stamps(r.file, r.seg, p[:n], at/stampSize)
	} else if r.lender != nil {
		err = r.lender.rd.Read(r.file, r.seg, p[:n], at)
	} else if fileOff, ok := r.seg.BlockOffset(at, n); !ok {
		err = r.seg.ReadStored(r.file, p[:n], at)
	} else if _, rerr := r.file.ReadAt(p[:n], fileOff); rerr != nil {
		err = r.seg.ReadError(rerr, at)
	}
	if err != nil {
		return 0, err
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// Search implements domain.RangeReader. A version 2 segment answers from its table.
func (r *logReader) Search(
	stamp telem.TimeStamp,
) (lower, upper int64, err error) {
	r.live()
	if r.seg.Version != segment.ProgressionVersion {
		return domain.SearchStamps(r, telem.Size(r.size), stamp)
	}
	return r.reader().Search(
		r.file,
		r.seg,
		int64(stamp),
		int64(r.offset)/stampSize,
		int64(r.size)/stampSize,
	)
}

// reader returns the segment reader that r decodes a version 2 segment through.
func (r *logReader) reader() *segment.Reader {
	if r.lender != nil {
		return r.lender.rd
	}
	return r.own
}

// Size implements domain.RangeReader.
func (r *logReader) Size() telem.Size {
	r.live()
	return telem.Size(r.size)
}

// Close implements domain.RangeReader. It gives r back to the engine, so r must not be
// used after it.
func (r *logReader) Close() error {
	r.live()
	if r.lender != nil {
		r.lender.open--
	}
	r.h.Release()
	r.hs.give(r.h)
	e := r.e
	e.giveSegmentReader(r.own)
	*r = logReader{}
	e.readers.Put(r)
	return nil
}

// live panics in a build with invariants when r went back to the engine.
func (r *logReader) live() {
	if invariants.Enabled && r.e == nil {
		panic("cesium: use of a pointer log range reader after its Close")
	}
}
