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
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// logView holds the Channels of a home clock, of the keys of a read on it, and of every
// other clock that the segments of those keys name, for one call of the read. It loads
// them from one request of the state's owner, at the first seek of each step of the
// call in which the state published. A load guesses the clocks of the last load, and
// loads again when a key names another. A key that a load drops keeps its last Channel
// for the rest of the call, and so does every key once a load drops a clock or cuts its
// stamps, since the keys take their stamps from the clocks. The cover of the engine
// keeps the segments of a kept Channel until the call ends and parks the view, so a
// read holds no file between its calls. A park keeps the Channels of a view that holds
// one load with no frozen or failed key, and the next call takes them back when it
// registers the count of that load again: the state published nothing since, so a load
// would give the same Channels, and the count keeps every file that they name.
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
	keys []ChannelKey
	chs  []viewKey
	// want counts the data keys that the open of the read has yet to add, until grow.
	want int
	next []*state.Channel
	live int
	cur  uint64
	// at is the publish count that the load of cur returned. It passes cur when the
	// load registered while the owner published.
	at     uint64
	loaded bool
	fresh  bool
	// kept is true from a park that kept the Channels of the load of cur until the next
	// load takes them back or drops them, or new bounds drop them.
	kept bool
	// bounds are the bounds of the data cursors, and reach the stamps that the clocks
	// must hold: the bounds, and from the start of each range of a data key that a load
	// found at their start. It shrinks only with new bounds, since a cursor can hold an
	// older load. Each End is exclusive.
	bounds, reach telem.TimeRange
	// A bounds change can require another load at the same count.
	moved bool
	// loads holds the registered count of each load whose Channels a key or a data
	// cursor uses, with its uses. The view unregisters a count after its last use.
	loads []viewLoad
	// cursors holds the data cursors of the view. The Close of the last releases every
	// use.
	cursors []*logCursor
	// extra holds each clock after the home clock that a load found.
	extra []*viewClock
	// The arrays back keys, chs, and next for a clock and one key, loads for two loads,
	// and cursors for one data cursor, so a view that fits allocates none of them. A
	// view must not be copied.
	keyArr    [2]ChannelKey
	chArr     [2]viewKey
	nextArr   [2]*state.Channel
	loadArr   [2]viewLoad
	cursorArr [1]*logCursor
}

// viewKey is the Channel of a key of a view, and the Window of the parts that hold the
// key, or nil when none does.
type viewKey struct {
	ch  *state.Channel
	win *checkpoint.Window
	// A frozen key keeps ch and the use of count, the load of ch, so the files that ch
	// names stay until the call ends. It reads windows of its parts as a live key does.
	frozen bool
	count  uint64
	// named reports whether a frozen key holds in clocks every clock that the records
	// of its parts can name.
	named  bool
	clocks []uint32
	// fault is the error of a failed part read of the key. The key reads nothing else
	// until the call ends.
	fault error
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
	v.loads, v.cursors = v.loadArr[:0], v.cursorArr[:0]
	v.add(clock)
}

// grow sizes the keys of v for the want data keys that the open of the read adds, so
// the open grows them once.
func (v *logView) grow() {
	n := len(v.keys) + v.want
	v.keys = slices.Grow(v.keys, v.want)
	v.chs = slices.Grow(v.chs, v.want)
	v.next = slices.Grow(v.next, n)
	v.cursors = slices.Grow(v.cursors, v.want)
	v.want = 0
}

// add adds clock to the keys of v, and returns its index.
func (v *logView) add(clock ChannelKey) int {
	v.keys = append(v.keys, clock)
	v.chs = append(v.chs, viewKey{})
	v.live++
	return len(v.keys) - 1
}

// join adds the data key to the keys of v, before the clocks of extra, and returns its
// index. No call of the read may run, so v holds no load and no clock has a cursor. The
// next seek loads v anew, since a load that the last park kept lacks key.
func (v *logView) join(key ChannelKey) int {
	if invariants.Enabled && v.loaded {
		panic("cesium: a key joins a pointer log view that holds a load")
	}
	if v.kept {
		v.unkeep()
	}
	i := len(v.keys) - len(v.extra)
	v.keys = slices.Insert(v.keys, i, key)
	v.chs = slices.Insert(v.chs, i, viewKey{})
	v.live++
	for _, x := range v.extra {
		x.src.nth++
	}
	return i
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
	if v.kept {
		v.unkeep()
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
	if v.loaded && !v.moved && v.e.state.Count() == v.at {
		return
	}
	v.moved = false
	count := v.e.register()
	if v.takeKept(count) {
		return
	}
	original := len(v.keys)
	var loaded uint64
	for {
		v.next = slices.Grow(v.next[:0], len(v.keys))[:len(v.keys)]
		loaded = v.e.state.Load(v.keys, v.next)
		if invariants.Enabled && count > loaded {
			panic(errors.Newf("cesium: a read registered %d, above its load at %d",
				count, loaded))
		}
		if !v.loaded && v.outside() {
			v.e.unregister(count)
			return
		}
		// The keys freeze first, so the reach covers the ranges of a key that freezes.
		v.freeze()
		v.readParts()
		if !v.addClocks() {
			break
		}
	}
	v.settle(original)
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
	v.cur, v.at, v.loaded = count, loaded, true
}

// takeKept takes back the load that the last park kept when count, which the load
// registered, is the count that the kept load returned, and reports whether it did. The
// count only grows, so an equal count means that the state published nothing since the
// kept load. Otherwise it drops the kept load.
func (v *logView) takeKept(count uint64) bool {
	if !v.kept {
		return false
	}
	if count != v.at {
		v.unkeep()
		return false
	}
	v.kept, v.loaded, v.cur = false, true, count
	v.use(count, v.live)
	v.ins.L.Debug("a read takes back the load of its last call")
	return true
}

// unkeep drops the Channels that the last park kept. Each key keeps its Window, which
// the next load keeps while it serves the Channel of the key.
func (v *logView) unkeep() {
	v.kept, v.live = false, len(v.keys)
	for i, k := range v.chs {
		if k.frozen || k.fault != nil || k.ch == nil {
			k.win = nil
		}
		v.chs[i] = viewKey{win: k.win}
	}
}

// The retained and parted stamps together bound the gaps between consecutive samples.
// Leave a miss unloaded so wider bounds still check the parts.
func (v *logView) outside() bool {
	if v.bounds.Start >= v.bounds.End {
		return false
	}
	parted := false
	for _, ch := range v.next[1 : len(v.keys)-len(v.extra)] {
		if ch == nil {
			continue
		}
		parted = parted || ch.Oldest != 0
		if ch.Last() < v.bounds.Start {
			continue
		}
		if r, ok := ch.At(0); ok && r.Start < v.bounds.End {
			return false
		}
		if ch.Oldest != 0 {
			if before, err := v.e.ckpt.Cache().Before(ch, v.bounds.End); err != nil ||
				!before {
				return false
			}
		}
	}
	return parted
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

// inParts reports whether a part holds records of the Channel that key i takes from the
// load in next.
func (v *logView) inParts(i int) bool {
	ch := v.given(i).ch
	return ch != nil && ch.Oldest != 0
}

// window sets the Window of key i for the Channel that it takes from the load in next
// and the stamps of tr, or nil when no part holds the key. It keeps the Window that
// serves them.
func (v *logView) window(i int, tr telem.TimeRange) {
	k := &v.chs[i]
	if !v.inParts(i) || k.fault != nil {
		k.win = nil
		return
	}
	ch := v.given(i).ch
	last := tr.End
	if tr.Start < last {
		last--
	}
	if k.win == nil || !k.win.Serves(ch, tr.Start, last) {
		w, err := v.e.ckpt.Cache().Window(ch, tr.Start, last)
		if err != nil {
			k.win, k.fault = nil, err
			return
		}
		v.ins.L.Debug(
			"a read loads the part window of a key",
			zap.Uint32("key", v.keys[i]),
		)
		k.win = w
	}
	if invariants.Enabled {
		checkWindow(ch, v.given(i).merge(), tr)
	}
}

// checkWindow panics when m lacks a pointer of ch that overlaps tr, or gives one from
// the parts after the last stamp in parts of ch.
func checkWindow(ch *state.Channel, m checkpoint.Merge, tr telem.TimeRange) {
	want := ch.SearchGE(tr.Start)
	for got, ok := m.SeekGE(tr.Start); ok && got.Start < tr.End; got, ok = m.Next(got) {
		if held, found := ch.At(want); found && held.Pointer == got.Pointer {
			want++
			continue
		}
		if got.Pointer.Last > ch.PartedLast {
			panic(errors.Newf(
				"cesium: a part holds a sample of key %d at %d, after its last stamp "+
					"in parts, %d",
				ch.Key,
				got.Pointer.Last,
				ch.PartedLast,
			))
		}
	}
	if held, ok := ch.At(want); ok && held.Pointer.First < tr.End {
		panic(errors.Newf(
			"cesium: a read of key %d lacks the pointer %+v that the state holds",
			ch.Key,
			held.Pointer,
		))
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
		v.addNamed(k.clocks)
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
func clockChannel(clock ChannelKey) channel.Channel {
	return channel.Channel{
		Key:      clock,
		IsIndex:  true,
		Index:    clock,
		DataType: telem.TimestampT,
	}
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
// settle.
func (v *logView) freeze() {
	cut := v.cut()
	for i, next := range v.next {
		k := v.chs[i]
		if k.frozen || k.ch == nil || (!cut && next != nil) {
			continue
		}
		v.live--
		v.chs[i].frozen, v.chs[i].count = true, v.cur
		if k.fault == nil {
			v.hold(i)
		}
	}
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
	clock := v.keys[i]
	for j, k := range v.chs {
		if !v.isClock(j) && k.frozen && k.ch != nil && k.fault == nil &&
			(slices.Contains(k.ch.Clocks(), clock) || slices.Contains(k.clocks, clock)) {
			return true
		}
	}
	return false
}

// hold finishes the freeze of key i. A frozen data key reads parts that no load of a
// clock reached yet, so it first names each clock that its parts can name. A failed
// read keeps the key frozen with its use and its fault until the call ends.
func (v *logView) hold(i int) {
	k := &v.chs[i]
	if v.isClock(i) || k.ch.Oldest == 0 {
		k.named, k.fault = true, nil
		return
	}
	clocks, err := v.e.ckpt.Cache().Clocks(k.ch)
	if err != nil {
		k.fault, k.win = err, nil
		return
	}
	k.named, k.clocks = true, clocks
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

// reset makes the view load again at its next seek.
func (v *logView) reset() { v.fresh = false }

// close drops c, a data cursor of v. The close of the last parks v.
func (v *logView) close(c *logCursor) {
	i, last := c.slot, len(v.cursors)-1
	if invariants.Enabled && v.cursors[i] != c {
		panic("cesium: the close of a pointer log cursor found another in its slot")
	}
	v.cursors[i] = v.cursors[last]
	v.cursors[i].slot = i
	v.cursors[last] = nil
	if v.cursors = v.cursors[:last]; last == 0 {
		v.park()
	}
}

// park ends a call of the read. It releases every load of v, frozen keys included, and
// the use of each data cursor, so the read holds no count until its next call. When
// keeps reports true, it keeps the Channels of v for the next call, as the type says,
// and otherwise the next call loads v anew. A cursor keeps its place while its key
// loads the same Channel, and finds it again by stamp otherwise.
func (v *logView) park() {
	keep := v.keeps()
	for _, l := range v.loads {
		v.e.unregister(l.count)
	}
	clear(v.loads)
	v.loads = v.loads[:0]
	for _, c := range v.cursors {
		c.drop()
	}
	v.fresh, v.loaded, v.moved = false, false, false
	if v.kept = keep; !keep {
		v.unkeep()
	}
}

// keeps reports whether a park may keep the Channels of v: v holds one load, that of
// cur, under the bounds of that load, and no key of v is frozen or failed.
func (v *logView) keeps() bool {
	if !v.loaded || v.moved || len(v.loads) != 1 || v.loads[0].count != v.cur ||
		v.live != len(v.keys) {
		return false
	}
	return !slices.ContainsFunc(v.chs, func(k viewKey) bool { return k.fault != nil })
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
	c, ok := s.view.e.cursors.Get().(*logCursor)
	if !ok {
		c = &logCursor{}
	}
	*c = logCursor{src: s}
	if !s.clock {
		c.slot = len(s.view.cursors)
		s.view.cursors = append(s.view.cursors, c)
	}
	return domain.NewCursor(c, cfg.Bounds)
}

// logCursor moves over the pointers of one key in time order. Each seek loads the
// visible Channel of the key, which never changes once the state publishes it.
type logCursor struct {
	src *logSource
	// slot is the index of a data cursor in the cursors of its view.
	slot   int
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
	// from, while counted is true. The cursor uses that load until its next seek, the
	// park of the view, or Close, since another cursor can load the view again before
	// then.
	counted bool
	from    uint64
	// cur is the range of the last valid move, which a failed Next or Prev keeps, as on
	// the old layout. A seek loads again, so one that finds no range leaves none.
	cur state.Range
	// parked is true from a park of the view that found c valid until its next seek.
	// The seek reads cur only to set seeked, since the next call places c again by
	// stamp. kept is true from that park until the first Valid, Next, or Prev of the
	// next call, which gives c its place back when its key loads the same Channel.
	parked, kept bool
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

// drop drops the use of the view of c, which a park of the view released. The cursor
// is not valid until resume or its next seek. It keeps its Channel, so no other Channel
// gets its address while c is parked.
func (c *logCursor) drop() {
	c.counted, c.parked, c.kept, c.valid = false, c.valid, c.valid, false
}

// resume gives a cursor that the last call left valid its place back when its key loads
// the same Channel, which a publish to the key would replace. The place then holds
// every pointer it held, so the call needs no seek.
func (c *logCursor) resume() {
	if !c.kept {
		return
	}
	c.kept = false
	ch := c.ch
	v := c.src.view
	if c.load(); ch != nil && c.ch == ch {
		c.parked, c.valid = false, true
		v.ins.L.Debug("a read keeps the place of a key from its last call")
		return
	}
	v.ins.L.Debug("a read seeks a key again, as the key changed since its last call")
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
		c.ch, c.win, c.err = nil, nil, k.fault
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
	if c.parked {
		var (
			r  state.Range
			ok bool
		)
		if c.ch != nil {
			r, ok = c.ch.At(pos)
		}
		c.unpark(r, ok)
	} else if !c.valid || pos < c.pos-1 || pos > c.pos+1 {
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
	if c.parked {
		c.unpark(r, ok)
	} else if !c.valid || !ok || !c.beside(r) {
		c.seeked = true
	}
	c.pos = noPosition
	if !c.take(r, ok) {
		c.cur = state.Range{}
	}
	return c.valid
}

// unpark sets seeked for r, the first place of a parked cursor that a seek found, as a
// move from cur would: a place on cur keeps it, a place beside cur is a step and clears
// it, and any other place sets it.
func (c *logCursor) unpark(r state.Range, ok bool) {
	c.parked = false
	switch {
	case !ok || !c.beside(r):
		c.seeked = true
	case r.Pointer.First != c.cur.Pointer.First:
		c.seeked = false
	}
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
	c.bounds, c.valid, c.parked, c.kept, c.err = bounds, false, false, false, nil
	if !c.src.clock {
		c.src.view.bound(bounds)
	}
}

// SeekLE implements domain.Ranges.
func (c *logCursor) SeekLE(_ context.Context, stamp telem.TimeStamp) bool {
	c.live()
	c.kept = false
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
	c.kept = false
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
	c.resume()
	c.seeked = false
	if c.valid && c.win != nil {
		return c.take(c.merge().Next(c.cur))
	}
	return c.valid && c.at(c.pos+1)
}

// Prev implements domain.Ranges.
func (c *logCursor) Prev() bool {
	c.live()
	c.resume()
	c.seeked = false
	if c.valid && c.win != nil {
		return c.take(c.merge().Prev(c.cur))
	}
	return c.valid && c.at(c.pos-1)
}

// Valid implements domain.Ranges.
func (c *logCursor) Valid() bool {
	c.live()
	c.resume()
	return c.valid
}

// Current implements domain.Ranges. The cursor is current while its key loads the
// Channel and Window that it steps in. A load of a newer one leaves it not valid until
// its next seek.
func (c *logCursor) Current() bool {
	c.live()
	c.resume()
	if !c.valid {
		return false
	}
	ch, win := c.ch, c.win
	c.load()
	c.valid = c.ch == ch && c.win == win
	return c.valid
}

// TimeRange implements domain.Ranges.
func (c *logCursor) TimeRange() telem.TimeRange {
	c.live()
	return c.cur.TimeRange()
}

// First implements domain.Ranges.
func (c *logCursor) First() telem.TimeStamp {
	c.live()
	return c.cur.Pointer.First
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

// DataType implements domain.Ranges.
func (c *logCursor) DataType() telem.DataType {
	c.live()
	if c.cur.Segment == nil {
		return ""
	}
	return telem.DataTypeCode(c.cur.Segment.DataType).DataType()
}

// Samples implements domain.Ranges.
func (c *logCursor) Samples() int64 {
	c.live()
	return int64(c.cur.Pointer.Samples)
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
	com, err := e.readCommitted(key, *r.Segment)
	if err != nil {
		return nil, err
	}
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
	if lender == nil {
		own = e.decoder()
	}
	*lr = logReader{
		e:      e,
		lender: lender,
		own:    own,
		seg:    com,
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
		s.view.close(c)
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
	// own is the reader that r reads through when lender is nil.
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
		err = r.own.ReadStored(r.file, r.seg, p[:n], at)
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
