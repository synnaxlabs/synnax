// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read

import (
	"context"
	"io"
	"slices"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/files"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/unary"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/telem"
	"go.uber.org/zap"
)

// LogView holds the Channels of the keys of a read, and of every clock that their
// segments name, for one call of the read. It loads them all from one request of the
// state's owner, at the first seek of each step of the call in which the state
// published, so a step reads one state. A load guesses the clocks of the last load, and
// loads again when a key names another. A key that a load drops keeps its last Channel
// for the rest of the call. When a load drops a clock or cuts its stamps, so do that
// clock, each key that it times, each other clock of those keys, and so on, since the
// keys take their stamps from the clocks. The cover of the engine
// keeps the segments of a kept Channel until the call ends and parks the view, so a
// read holds no file between its calls. A park keeps the Channels of a view that holds
// one load with no frozen or failed key, and the next call takes them back when it
// registers the count of that load again: the state published nothing since, so a load
// would give the same Channels, and the count keeps every file that they name.
//
// Of a key that parts hold, a load reads only the records that the read can reach:
// those in the bounds for a data key, and for a clock also those back to the start of a
// range that it times and that the bounds cut, since a lookup counts the samples from
// there. A step of a cursor reads no part.
type LogView struct {
	// Shared is what v came from and goes back to.
	Shared *Reads
	ins    alamos.Instrumentation
	// keys holds the data keys of the read, and then its clocks, and Chs their
	// Channels. next is the array that the next load fills. live counts the keys that
	// do not keep their last Channel, whose Channels came from the load of cur.
	keys []channel.Key
	Chs  []ViewKey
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
	// bounds are the bounds of the data cursors. Their End is exclusive.
	bounds telem.TimeRange
	// A bounds change can require another load at the same count.
	moved bool
	// loads holds the registered count of each load whose Channels a key or a data
	// cursor uses, with its uses. The view unregisters a count after its last use.
	loads []viewLoad
	// cursors holds the data cursors of the view. The Close of the last releases every
	// use.
	cursors []*logCursor
	// clocks holds the clocks of the read in the order of keys: those of the newest
	// segments, and those that a load found. byClock finds them in a read on more than
	// maxScannedClocks clocks.
	clocks  []*viewClock
	byClock map[channel.Key]*viewClock
	// sources holds the source of each data key, also of one that joins after the open.
	// The open sizes it, and it never moves, since the cursors keep their sources.
	sources []logSource
	// The arrays back keys, Chs, and next for a clock and one key, loads for two loads,
	// cursors for one data cursor, sources for its source, and clocks for the clock
	// clock0, so a view that fits allocates none of them. A view must not be copied.
	clock0    viewClock
	clockArr  [1]*viewClock
	sourceArr [1]logSource
	keyArr    [2]channel.Key
	chArr     [2]ViewKey
	nextArr   [2]*state.Channel
	loadArr   [2]viewLoad
	cursorArr [1]*logCursor
}

// ViewKey is the Channel of a key of a view, and the Window of the parts that hold the
// key, or nil when none does.
type ViewKey struct {
	ch  *state.Channel
	win *checkpoint.Window
	// outside is true for a data key that parts hold and that has no sample in the
	// bounds. It has no window, so it reads no part.
	outside bool
	// A frozen key keeps ch and the use of the load of ch, so the files that ch names
	// stay until the call ends. It reads windows of its parts as a live key does.
	frozen bool
	// clocks holds every clock that the records of the parts of a frozen key can name.
	clocks []uint32
	// fault is the error of a failed part read of the key. The key reads nothing else
	// until the call ends.
	fault error
}

// merge returns the pointers of k in time order.
func (k ViewKey) merge() checkpoint.Merge {
	return checkpoint.Merge{Channel: k.ch, Window: k.win}
}

// viewLoad is the registered count of a load of a view, and the uses of its Channels.
type viewLoad struct {
	count uint64
	uses  int
}

// viewClock is a clock of a view: the source of its key, and its index.
type viewClock struct {
	src logSource
	idx index.Domain
	// start is the first stamp that the clock must hold: the start of the bounds, or of
	// an earlier range that the clock times and a load found there. It moves forward
	// only with new bounds, since a cursor can hold an older load.
	start telem.TimeStamp
	// cut is true while a freeze finds that the clock keeps its last Channel.
	cut bool
}

// maxScannedClocks is the most clocks of a read that a lookup finds by a scan. A read
// on more clocks finds them in a map, so its open stays linear in the channels.
const maxScannedClocks = 8

// NewLogView returns a view with room for keys data keys, from the pool of shared when
// it holds one.
func NewLogView(shared *Reads, ins alamos.Instrumentation, keys int) *LogView {
	v, ok := shared.views.Get().(*LogView)
	if !ok {
		v = &LogView{}
	} else if invariants.Enabled && v.Shared != nil {
		panic("cesium: the pool holds a pointer log view that its free did not clear")
	}
	v.Shared, v.ins = shared, ins
	if v.keys == nil {
		v.keys, v.Chs, v.next = v.keyArr[:0], v.chArr[:0], v.nextArr[:0]
		v.loads, v.cursors, v.sources = v.loadArr[:0], v.cursorArr[:0], v.sourceArr[:0]
		v.clockArr[0] = &v.clock0
		v.clocks = v.clockArr[:0]
	}
	v.keys = slices.Grow(v.keys, keys+1)
	v.Chs = slices.Grow(v.Chs, keys+1)
	v.next = slices.Grow(v.next, keys+1)
	v.cursors = slices.Grow(v.cursors, keys)
	v.sources = slices.Grow(v.sources, keys)[:keys]
	return v
}

// Free clears v and gives it back to its pool. The iterators of the read must be
// closed, and v must not be used after it. v keeps its empty arrays and its cleared
// clocks for the next read.
func (v *LogView) Free() {
	shared := v.Shared
	clear(v.Chs)
	// A load can fill fewer entries than an earlier one, so next can hold more past its
	// end.
	clear(v.next[:cap(v.next)])
	clear(v.loads)
	clear(v.cursors)
	clear(v.sources)
	clear(v.byClock)
	for _, x := range v.clocks {
		*x = viewClock{}
	}
	*v = LogView{
		keys:    v.keys[:0],
		Chs:     v.Chs[:0],
		next:    v.next[:0],
		loads:   v.loads[:0],
		cursors: v.cursors[:0],
		sources: v.sources[:0],
		clocks:  v.clocks[:0],
		byClock: v.byClock,
		// clocks can still be on the array, which holds clock0.
		clockArr: [1]*viewClock{&v.clock0},
	}
	shared.views.Put(v)
}

// Fill sets next to the visible state of each key of v, and returns that of each of
// others, keys that v does not hold, all from one load. A key that the state does not
// hold has nil. It also returns the publish count of the load. The next Fill overwrites
// the Channels.
func (v *LogView) Fill(others []channel.Key) (chs []*state.Channel, count uint64) {
	n := len(v.keys)
	v.keys = append(v.keys, others...)
	chs = slices.Grow(v.next[:0], len(v.keys))[:len(v.keys)]
	count = v.Shared.E.State.Load(v.keys, chs)
	v.keys, v.next = v.keys[:n], chs[:n]
	return chs[n:], count
}

// clock returns the clock of v with key, or nil.
func (v *LogView) clock(key channel.Key) *viewClock {
	if len(v.byClock) > 0 {
		return v.byClock[key]
	}
	for _, x := range v.clocks {
		if v.keys[x.src.nth] == key {
			return x
		}
	}
	return nil
}

// addClock adds the clock key to the end of the keys of v, unless v holds it, and
// returns it.
func (v *LogView) addClock(key channel.Key) *viewClock {
	if x := v.clock(key); x != nil {
		return x
	}
	n := len(v.clocks)
	v.clocks = slices.Grow(v.clocks, 1)[:n+1]
	if v.clocks[n] == nil {
		v.clocks[n] = &viewClock{}
	}
	x := v.clocks[n]
	x.src = logSource{view: v, nth: len(v.keys), clock: true}
	x.start = v.bounds.Start
	x.idx = index.Domain{
		Instrumentation: v.ins,
		DB:              &x.src,
		Channel:         ClockChannel(key),
	}
	v.keys = append(v.keys, key)
	v.Chs = append(v.Chs, ViewKey{})
	v.live++
	switch {
	case len(v.byClock) > 0:
		v.byClock[key] = x
	case len(v.clocks) > maxScannedClocks:
		if v.byClock == nil {
			v.byClock = make(map[channel.Key]*viewClock, 2*len(v.clocks))
		}
		for _, x := range v.clocks {
			v.byClock[v.keys[x.src.nth]] = x
		}
	}
	return x
}

// Join adds the data key and clock, the clock of its newest segment, to v, and returns
// the source of the key and the index of the clock. No call of the read may run, so v
// holds no load and no clock has a cursor. The next seek loads v anew, since a load
// that the last park kept lacks key.
func (v *LogView) Join(key, clock channel.Key) (*logSource, *index.Domain) {
	if invariants.Enabled && v.loaded {
		panic("cesium: a key joins a pointer log view that holds a load")
	}
	if v.kept {
		v.dropParked()
	}
	i := len(v.keys) - len(v.clocks)
	v.keys = slices.Insert(v.keys, i, key)
	v.Chs = slices.Insert(v.Chs, i, ViewKey{})
	v.live++
	for _, x := range v.clocks {
		x.src.nth++
	}
	s := &v.sources[i]
	*s = logSource{view: v, nth: i}
	return s, &v.addClock(clock).idx
}

var _ unary.Indexes = (*LogView)(nil)

// Of implements unary.Indexes. It panics when clock is not a clock of v, since every
// range of a key of v comes from a load that added the clocks of the key.
func (v *LogView) Of(clock uint32) *index.Domain {
	x := v.clock(clock)
	if x == nil {
		panic(errors.Newf("cesium: clock %d is not a clock of the read", clock))
	}
	return &x.idx
}

// Names returns the lists of the clocks that the records of k name, or none for a key
// that reads no stamps: one outside the bounds, or one with a fault.
func (k ViewKey) Names() (lists [3][]uint32) {
	if k.outside || k.fault != nil {
		return lists
	}
	if lists[0] = k.clocks; k.ch != nil {
		lists[1] = k.ch.Clocks()
	}
	if k.win != nil {
		lists[2] = k.win.Clocks()
	}
	return lists
}

// Variable reports whether the read can reach samples of a variable type in k. The type
// of each segment counts, as a channel can change its type.
func (k ViewKey) Variable() bool {
	return !k.outside && k.fault == nil &&
		(k.ch != nil && k.ch.Variable() || k.win != nil && k.win.Variable())
}

// CountClocks returns the sum over the data keys of v of the clocks that each names,
// and at least one for each key.
func (v *LogView) CountClocks() int {
	total := 0
	for i := range len(v.keys) - len(v.clocks) {
		lists, n := v.Chs[i].Names(), 0
		for l, clocks := range lists {
			for _, clock := range clocks {
				if !slices.ContainsFunc(lists[:l], func(earlier []uint32) bool {
					return slices.Contains(earlier, clock)
				}) {
					n++
				}
			}
		}
		total += max(1, n)
	}
	return total
}

// isClock reports whether key i of v is a clock.
func (v *LogView) isClock(i int) bool { return i >= len(v.keys)-len(v.clocks) }

// bound sets the bounds of the data cursors of v, which all get the same ones. The next
// seek loads again when the last load read only the parts that the last bounds reach.
func (v *LogView) bound(bounds telem.TimeRange) {
	if bounds = bounds.MakeValid(); bounds == v.bounds {
		return
	}
	if v.kept {
		v.dropParked()
	}
	v.bounds = bounds
	for _, x := range v.clocks {
		x.start = bounds.Start
	}
	if slices.ContainsFunc(v.Chs, func(k ViewKey) bool {
		return k.win != nil || k.outside
	}) {
		v.fresh, v.moved = false, true
	}
}

// key returns key i of v in the load of the step. For a key that loads on, it also
// returns the registered count of that load, and true.
func (v *LogView) key(i int) (ViewKey, uint64, bool) {
	v.Load()
	if !v.loaded || v.Chs[i].frozen {
		return v.Chs[i], 0, false
	}
	return v.Chs[i], v.cur, true
}

// Load loads the live keys of v again when the step is new and the state published
// since the count that the last load registered, or when the bounds moved. It registers
// the count of the load first, as Register says.
func (v *LogView) Load() { v.LoadWith(nil) }

// LoadWith is Load with take, which is nil, or fills v as Fill does and can add keys to
// v. A seek takes the pending keys of its read with it, so it reads them and the keys
// of v from one state. take needs a view that holds no load.
func (v *LogView) LoadWith(take func() uint64) {
	if v.fresh || (v.loaded && v.live == 0 && !v.moved) {
		return
	}
	v.fresh = true
	if v.loaded && !v.moved && v.Shared.E.State.Count() == v.at {
		return
	}
	v.moved = false
	count := v.Shared.E.Register()
	if v.takeKept(count, take != nil) {
		return
	}
	original := len(v.keys)
	var loaded uint64
	for {
		if take != nil {
			loaded = take()
		} else {
			_, loaded = v.Fill(nil)
		}
		if invariants.Enabled && count > loaded {
			panic(errors.Newf("cesium: a read registered %d, above its load at %d",
				count, loaded))
		}
		if !v.loaded && v.outside() {
			v.Shared.E.Unregister(count)
			return
		}
		// The keys freeze first, so a clock reaches the ranges of a key that freezes. A
		// window can then name a frozen clock.
		v.freeze()
		v.readParts()
		for v.freeze() {
			v.readParts()
		}
		if !v.addClocks() {
			break
		}
	}
	v.settle(original)
	if v.live == 0 {
		v.Shared.E.Unregister(count)
		return
	}
	previous := 0
	for i := range v.Chs {
		v.Chs[i] = v.given(i)
		if v.loaded && i < original && !v.Chs[i].frozen {
			previous++
		}
	}
	if v.use(count, v.live) {
		// The view already holds this count. Drop only the extra registration.
		v.Shared.E.Unregister(count)
	}
	if previous > 0 {
		v.release(v.cur, previous)
	}
	v.cur, v.at, v.loaded = count, loaded, true
}

// takeKept takes back the load that the last park kept when count, which the load
// registered, is the count that the kept load returned, and reports whether it did. The
// count only grows, so an equal count means that the state published nothing since the
// kept load. Otherwise, or when the load takes keys that the kept one lacks, it drops
// the kept load.
func (v *LogView) takeKept(count uint64, takes bool) bool {
	if !v.kept {
		return false
	}
	if takes || count != v.at {
		v.dropParked()
		return false
	}
	v.kept, v.loaded, v.cur = false, true, count
	v.use(count, v.live)
	v.ins.L.Debug("a read takes back the load of its last call")
	return true
}

// dropParked drops the Channels that the last park kept. Each key keeps its Window,
// which the next load keeps while it serves the Channel of the key.
func (v *LogView) dropParked() {
	v.kept, v.live = false, len(v.keys)
	for i, k := range v.Chs {
		if k.frozen || k.fault != nil || k.ch == nil {
			k.win = nil
		}
		v.Chs[i] = ViewKey{win: k.win}
	}
}

// outside reports whether parts hold a data key of the load in next and no data key has
// a sample in the bounds. The caller leaves such a load out, so wider bounds still
// check the parts.
func (v *LogView) outside() bool {
	parted := false
	for _, ch := range v.next[:len(v.keys)-len(v.clocks)] {
		if ch == nil {
			continue
		}
		if !v.misses(ch) {
			return false
		}
		parted = parted || ch.Oldest != 0
	}
	return parted
}

// misses reports whether ch has no sample in the bounds. It reads no part: the retained
// and the parted stamps of ch together bound the gaps between its samples.
func (v *LogView) misses(ch *state.Channel) bool {
	if v.bounds.Start >= v.bounds.End {
		return false
	}
	if ch.Last() < v.bounds.Start {
		return true
	}
	if r, ok := ch.At(0); ok && r.Start < v.bounds.End {
		return false
	}
	if ch.Oldest == 0 {
		return true
	}
	before, err := v.Shared.E.Ckpt.Cache().Before(ch, v.bounds.End)
	return err == nil && before
}

// Skips reports whether the read takes no sample from key i in its load, because the
// key has none in the bounds or a read of its parts failed.
func (v *LogView) Skips(i int) bool {
	k := v.Chs[i]
	if k.outside || k.fault != nil || k.ch == nil {
		return true
	}
	// The load has already looked up a key that parts hold.
	return k.ch.Oldest == 0 && v.misses(k.ch)
}

// given returns key i as the load in next gives it: with its last Channel when it is
// frozen, and the one in next otherwise.
func (v *LogView) given(i int) ViewKey {
	k := v.Chs[i]
	if !k.frozen {
		k.ch = v.next[i]
	}
	return k
}

// readParts sets the Window of each key that parts hold for the load in next, read
// through the part cache while the load is registered, so the parts stay. The window of
// a clock starts at its start, which first moves back over the first ranges of the data
// keys that it times.
func (v *LogView) readParts() {
	parted := false
	for i := range v.next {
		if v.isClock(i) {
			parted = parted || v.inParts(i)
			continue
		}
		k := &v.Chs[i]
		if k.outside = v.inParts(i) && v.misses(v.given(i).ch); k.outside {
			k.win = nil
			continue
		}
		v.window(i, v.bounds)
	}
	if parted {
		v.growReach()
	}
	for _, x := range v.clocks {
		v.window(x.src.nth, x.start.Range(v.bounds.End))
	}
}

// growReach moves the start of each clock back to the start of the ranges that it times
// and the start of the bounds cuts.
func (v *LogView) growReach() {
	for i := range v.next {
		k := v.given(i)
		if v.isClock(i) || k.ch == nil || k.fault != nil || k.outside {
			continue
		}
		r, ok := k.merge().SeekGE(v.bounds.Start)
		if !ok {
			continue
		}
		if x := v.clock(r.Segment.Clock); x != nil {
			x.start = min(x.start, r.Start)
		}
	}
}

// inParts reports whether a part holds records of the Channel that key i takes from the
// load in next.
func (v *LogView) inParts(i int) bool {
	ch := v.given(i).ch
	return ch != nil && ch.Oldest != 0
}

// window sets the Window of key i for the Channel that it takes from the load in next
// and the stamps of tr, or nil when no part holds the key. It keeps the Window that
// serves them.
func (v *LogView) window(i int, tr telem.TimeRange) {
	k := &v.Chs[i]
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
		w, err := v.Shared.E.Ckpt.Cache().Window(ch, tr.Start, last)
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
// whether it added one, so the load must fill next again. A clock that it adds has no
// use of the previous registration.
func (v *LogView) addClocks() bool {
	n := len(v.keys)
	for i := range v.next {
		k := v.given(i)
		if v.isClock(i) || k.ch == nil {
			continue
		}
		for _, clocks := range k.Names() {
			for _, clock := range clocks {
				v.addClock(clock)
			}
		}
	}
	return len(v.keys) > n
}

// ClockChannel returns the index channel of clock. It builds the channel from the key,
// since a data channel stays readable after Open skips its index or a Delete takes it.
func ClockChannel(clock channel.Key) channel.Channel {
	return channel.Channel{
		Key:      clock,
		IsIndex:  true,
		Index:    clock,
		DataType: telem.TimestampT,
	}
}

// cut marks each clock that keeps its last Channel over the load in next, and reports
// whether it marked one: a frozen clock, one that the load drops or whose stamps it
// cuts, and each clock that shares a data key with a marked one. The key freezes, so a
// clock that loads on would give a commit on it to its other keys, and not to that key.
func (v *LogView) cut() bool {
	found := false
	for _, x := range v.clocks {
		i := x.src.nth
		last, next := v.Chs[i].ch, v.next[i]
		x.cut = v.Chs[i].frozen ||
			(last != nil && (next == nil || next.Cuts != last.Cuts))
		found = found || x.cut
	}
	for spread := found; spread; {
		spread = false
		for i := range len(v.keys) - len(v.clocks) {
			if v.namesCut(i) && v.mark(i) {
				spread = true
			}
		}
	}
	return found
}

// namesCut reports whether data key i names a marked clock, in its last Channel or in
// the load in next.
func (v *LogView) namesCut(i int) bool {
	lists := v.Chs[i].Names()
	if slices.ContainsFunc(lists[:], v.marked) {
		return true
	}
	return !v.Chs[i].frozen && v.next[i] != nil && v.marked(v.next[i].Clocks())
}

// marked reports whether one of clocks is a marked clock of v.
func (v *LogView) marked(clocks []uint32) bool {
	return slices.ContainsFunc(clocks, func(clock uint32) bool {
		x := v.clock(clock)
		return x != nil && x.cut
	})
}

// mark marks each clock that the last Channel of data key i names, and reports whether
// it marked a new one.
func (v *LogView) mark(i int) bool {
	found := false
	for _, clocks := range v.Chs[i].Names() {
		for _, clock := range clocks {
			if x := v.clock(clock); x != nil && !x.cut {
				x.cut, found = true, true
			}
		}
	}
	return found
}

// stops reports whether key i keeps its last Channel over the load in next, after cut
// marked the clocks: a marked clock, or a data key that names one.
func (v *LogView) stops(i int) bool {
	if n := i - (len(v.keys) - len(v.clocks)); n >= 0 {
		return v.clocks[n].cut
	}
	return v.namesCut(i)
}

// freeze freezes each live key that the load in next drops, and each one that a cut
// stops, and reports whether it froze one. It leaves the keys that have no Channel yet
// to settle.
func (v *LogView) freeze() bool {
	cut, froze := v.cut(), false
	for i, next := range v.next {
		k := v.Chs[i]
		if k.frozen || k.ch == nil || (next != nil && (!cut || !v.stops(i))) {
			continue
		}
		froze = true
		v.live--
		v.Chs[i].frozen = true
		if k.fault == nil {
			v.hold(i)
		}
	}
	return froze
}

// settle freezes the live keys without a Channel that cannot load on, once next holds
// every clock that a frozen key names. A clock that a frozen key names and that no cut
// ever reached holds in next every stamp that the key takes from it, so it loads on.
// Another such clock may have lost stamps, so it freezes with none, and a read of the
// ranges that it times fails. A data key that a cut stops freezes with none too.
func (v *LogView) settle(original int) {
	if v.live == len(v.keys) {
		return
	}
	cut := v.cut()
	for i, next := range v.next {
		if k := v.Chs[i]; k.frozen || k.ch != nil {
			continue
		}
		named := v.timesFrozen(i)
		if named && next != nil && next.Cuts == 0 {
			continue
		}
		if named || (cut && v.stops(i)) {
			v.Chs[i] = ViewKey{frozen: true}
			v.live--
			if i < original {
				v.release(v.cur, 1)
			}
		}
	}
}

// timesFrozen reports whether key i is a clock that a frozen data key names.
func (v *LogView) timesFrozen(i int) bool {
	if !v.isClock(i) {
		return false
	}
	clock := v.keys[i]
	for j, k := range v.Chs {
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
func (v *LogView) hold(i int) {
	k := &v.Chs[i]
	if v.isClock(i) || k.ch.Oldest == 0 {
		return
	}
	clocks, err := v.Shared.E.Ckpt.Cache().Clocks(k.ch)
	if err != nil {
		k.fault, k.win = err, nil
		return
	}
	k.clocks = clocks
}

// use adds n uses of count and reports whether the view already held it.
func (v *LogView) use(count uint64, n int) bool {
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
func (v *LogView) release(count uint64, n int) {
	for i := range v.loads {
		if v.loads[i].count != count {
			continue
		}
		if v.loads[i].uses -= n; v.loads[i].uses == 0 {
			v.loads = slices.Delete(v.loads, i, i+1)
			v.Shared.E.Unregister(count)
		}
		return
	}
	panic(errors.Newf("cesium: release of count %d, which the view does not use",
		count))
}

// Reset makes the view load again at its next seek.
func (v *LogView) Reset() {
	if invariants.Enabled && v.Shared == nil {
		panic("cesium: use of a pointer log view after the Close of its iterator")
	}
	v.fresh = false
}

// close drops c, a data cursor of v. The close of the last parks v.
func (v *LogView) close(c *logCursor) {
	i, last := c.slot, len(v.cursors)-1
	if invariants.Enabled && v.cursors[i] != c {
		panic("cesium: the close of a pointer log cursor found another in its slot")
	}
	v.cursors[i] = v.cursors[last]
	v.cursors[i].slot = i
	v.cursors[last] = nil
	if v.cursors = v.cursors[:last]; last == 0 {
		v.Park()
	}
}

// Park ends a call of the read. It releases every load of v, frozen keys included, and
// the use of each data cursor, so the read holds no count until its next call. When
// keeps reports true, it keeps the Channels of v for the next call, as the type says,
// and otherwise the next call loads v anew. A cursor keeps its place while its key
// loads the same Channel, and finds it again by stamp otherwise.
func (v *LogView) Park() {
	keep := v.keeps()
	for _, l := range v.loads {
		v.Shared.E.Unregister(l.count)
	}
	clear(v.loads)
	v.loads = v.loads[:0]
	for _, c := range v.cursors {
		c.drop()
	}
	v.fresh, v.loaded, v.moved = false, false, false
	if v.kept = keep; !keep {
		v.dropParked()
	}
}

// keeps reports whether a park may keep the Channels of v: v holds one load, that of
// cur, under the bounds of that load, and no key of v is frozen or failed.
func (v *LogView) keeps() bool {
	if !v.loaded || v.moved || len(v.loads) != 1 || v.loads[0].count != v.cur ||
		v.live != len(v.keys) {
		return false
	}
	return !slices.ContainsFunc(v.Chs, func(k ViewKey) bool { return k.fault != nil })
}

// logSource opens the cursors of key nth of view on the pointer log layout, for one
// read. The source of a clock of view is that of its index.
type logSource struct {
	view *LogView
	nth  int
	// clock is true when key nth is a clock of view, whose cursors the index lookups
	// open and close within one call, and false for a data key.
	clock bool
}

var _ domain.Source = (*logSource)(nil)

// OpenCursor implements domain.Source.
func (s *logSource) OpenCursor(bounds telem.TimeRange) domain.Cursor {
	c, ok := s.view.Shared.cursors.Get().(*logCursor)
	if !ok {
		c = &logCursor{}
	}
	*c = logCursor{src: s}
	if !s.clock {
		c.slot = len(s.view.cursors)
		s.view.cursors = append(s.view.cursors, c)
	}
	c.SetBounds(bounds)
	return c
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
	// cur is the range of the last valid move, which a failed Next or Prev keeps. A
	// seek loads again, so one that finds no range leaves none.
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

var _ domain.Cursor = (*logCursor)(nil)

// live panics in a build with invariants when c went back to its pool.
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
	if c.take(c.ch.At(pos)) {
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

// seek moves the cursor to position pos of ch, which a seek just loaded. A seek that
// finds no range leaves the cursor with none, so it never offers a range outside its
// load.
func (c *logCursor) seek(pos int) bool {
	r, ok := c.ch.At(pos)
	if c.parked {
		c.unpark(r, ok)
	} else if !c.valid || pos < c.pos-1 || pos > c.pos+1 {
		c.seeked = true
	}
	return c.finish(r, ok, pos)
}

// land moves the cursor to r, which a seek just found with its merge, or to no range
// when ok is false. It sets seeked as seek does.
func (c *logCursor) land(r state.Range, ok bool) bool {
	if c.parked {
		c.unpark(r, ok)
	} else if !c.valid || !ok || !c.beside(r) {
		c.seeked = true
	}
	return c.finish(r, ok, noPosition)
}

// finish ends a seek at r and pos, or at no range when r is not valid.
func (c *logCursor) finish(r state.Range, ok bool, pos int) bool {
	c.pos = pos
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

// SetBounds implements domain.Cursor.
func (c *logCursor) SetBounds(bounds telem.TimeRange) {
	c.live()
	c.bounds, c.valid, c.parked, c.kept, c.err = bounds, false, false, false, nil
	if !c.src.clock {
		c.src.view.bound(bounds)
	}
}

// SeekFirst implements domain.Cursor.
func (c *logCursor) SeekFirst(ctx context.Context) bool {
	return c.SeekGE(ctx, c.bounds.Start)
}

// SeekLast implements domain.Cursor.
func (c *logCursor) SeekLast(ctx context.Context) bool {
	return c.SeekLE(ctx, c.bounds.End-1)
}

// SeekLE implements domain.Cursor.
func (c *logCursor) SeekLE(_ context.Context, stamp telem.TimeStamp) bool {
	c.live()
	c.kept = false
	if c.load(); c.ch == nil {
		return c.land(state.Range{}, false)
	}
	if c.win != nil {
		return c.land(c.merge().SeekLE(stamp))
	}
	return c.seek(c.ch.SearchLE(stamp))
}

// SeekGE implements domain.Cursor.
func (c *logCursor) SeekGE(_ context.Context, stamp telem.TimeStamp) bool {
	c.live()
	c.kept = false
	if c.load(); c.ch == nil {
		return c.land(state.Range{}, false)
	}
	if c.win != nil {
		return c.land(c.merge().SeekGE(stamp))
	}
	return c.seek(c.ch.SearchGE(stamp))
}

// Next implements domain.Cursor.
func (c *logCursor) Next() bool {
	c.live()
	c.resume()
	c.seeked = false
	if c.valid && c.win != nil {
		return c.take(c.merge().Next(c.cur))
	}
	return c.valid && c.at(c.pos+1)
}

// Prev implements domain.Cursor.
func (c *logCursor) Prev() bool {
	c.live()
	c.resume()
	c.seeked = false
	if c.valid && c.win != nil {
		return c.take(c.merge().Prev(c.cur))
	}
	return c.valid && c.at(c.pos-1)
}

// Valid implements domain.Cursor.
func (c *logCursor) Valid() bool {
	c.live()
	c.resume()
	return c.valid
}

// Current implements domain.Cursor. The cursor is current while its key loads the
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

// TimeRange implements domain.Cursor.
func (c *logCursor) TimeRange() telem.TimeRange {
	c.live()
	return c.cur.TimeRange()
}

// First implements domain.Cursor.
func (c *logCursor) First() telem.TimeStamp {
	c.live()
	return c.cur.Pointer.First
}

// Alignment implements domain.Cursor.
func (c *logCursor) Alignment() telem.Alignment {
	c.live()
	return c.cur.Pointer.Alignment
}

// Clock implements domain.Cursor.
func (c *logCursor) Clock() uint32 {
	c.live()
	if c.cur.Segment == nil {
		return 0
	}
	return c.cur.Segment.Clock
}

// DataType implements domain.Cursor.
func (c *logCursor) DataType() telem.DataType {
	c.live()
	if c.cur.Segment == nil {
		return ""
	}
	return telem.DataTypeCode(c.cur.Segment.DataType).DataType()
}

// Unit implements domain.Cursor.
func (c *logCursor) Unit() uint16 {
	c.live()
	if c.cur.Segment == nil {
		return 0
	}
	return c.cur.Segment.Unit
}

// Samples implements domain.Cursor.
func (c *logCursor) Samples() int64 {
	c.live()
	return int64(c.cur.Pointer.Samples)
}

// Seekable implements domain.Cursor. A version 0 segment has no trailers to search.
func (c *logCursor) Seekable() bool {
	c.live()
	return c.cur.Segment != nil && c.cur.Segment.Version != 0
}

// Size implements domain.Cursor.
func (c *logCursor) Size() telem.Size {
	c.live()
	return telem.Size(c.cur.Pointer.Length)
}

// Location implements domain.Cursor.
func (c *logCursor) Location() domain.Location {
	c.live()
	return domain.Location{
		Segment: c.cur.Segment.ID,
		Offset:  c.cur.Pointer.Offset,
	}
}

// OpenReader implements domain.Cursor.
func (c *logCursor) OpenReader(context.Context) (domain.RangeReader, error) {
	c.live()
	r, shared, key := c.cur, c.src.view.Shared, c.src.view.keys[c.src.nth]
	files := shared.E.Files
	com, err := files.ReadCommitted(key, *r.Segment)
	if err != nil {
		return nil, err
	}
	file, err := files.Hold(key, *r.Segment)
	if err != nil {
		return nil, err
	}
	lr, ok := shared.readers.Get().(*logReader)
	if !ok {
		lr = &logReader{}
	}
	if c.rd == nil {
		c.rd = files.Reader()
	}
	var lender *logCursor
	var own *segment.Reader
	if c.rd != nil {
		c.rd.UseCache(c.seeked)
		lender = c
		c.open++
	} else {
		own = files.Decoder()
	}
	c.seeked = false
	*lr = logReader{
		shared: shared,
		lender: lender,
		own:    own,
		seg:    com,
		file:   file,
		offset: r.Pointer.Offset,
		size:   r.Pointer.Length,
		buf:    lr.buf,
	}
	return lr, nil
}

// Error implements domain.Cursor.
func (c *logCursor) Error() error {
	c.live()
	return c.err
}

// Close implements domain.Cursor. Each range reader of c must close before it. The
// Close of a data cursor releases its use of the view, and every use of the view after
// the last data cursor of the view. It gives c back to its pool, so c must not be
// used after it.
func (c *logCursor) Close() error {
	c.live()
	if invariants.Enabled && c.open > 0 {
		panic("cesium: close of a pointer log cursor with an open range reader")
	}
	s := c.src
	shared := s.view.Shared
	shared.E.Files.GiveReader(c.rd)
	if !s.clock {
		if c.counted {
			s.view.release(c.from, 1)
		}
		s.view.close(c)
	}
	err := c.err
	*c = logCursor{}
	shared.cursors.Put(c)
	return err
}

// logReader reads the bytes of one pointer from its segment file, through a handle that
// no other read holds, which it holds open until Close. It registers nothing: the use
// of its cursor or its view keeps the segment for the call that opens and closes it.
// With read checks on, it checks each block that it reads.
type logReader struct {
	// shared is what r came from and goes back to, or nil after the Close of r.
	shared *Reads
	// lender is the cursor whose segment reader r reads through, or nil when reads are
	// not checked.
	lender *logCursor
	// own is the reader that r reads through when lender is nil.
	own    *segment.Reader
	seg    segment.Committed
	file   files.HeldFile
	offset uint32
	size   uint32
	// sought is the position and the offset of the last sample that SampleOffset found.
	sought struct{ n, off int64 }
	// buf is scratch space for SampleOffset and CountWithin, which r keeps when it goes
	// back to its pool.
	buf []byte
}

var _ domain.RangeReader = (*logReader)(nil)

// ReadAt implements domain.RangeReader. A read past the end of the pointer returns the
// bytes before it with io.EOF. A segment file shorter than the pointer, or a block that
// fails its check on two reads, returns an error that wraps place.ErrCorrupt. A read of
// an encoded segment decodes its samples, so it must cover whole samples.
func (r *logReader) ReadAt(p []byte, off int64) (int, error) {
	r.live()
	if off >= int64(r.size) {
		return 0, io.EOF
	}
	n := int(min(int64(len(p)), int64(r.size)-off))
	if err := r.read(p[:n], int64(r.offset)+off); err != nil {
		return 0, err
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// read reads the bytes of the segment of r from at on into p.
func (r *logReader) read(p []byte, at int64) error {
	switch r.seg.Version {
	case segment.ProgressionVersion:
		if at%segment.StampSize != 0 || len(p)%segment.StampSize != 0 {
			return errors.Newf("read of %d bytes at offset %d of a version 2 "+
				"segment holds no whole stamps", len(p), at)
		}
		return r.reader().Stamps(r.file.ReaderAt, r.seg, p, at/segment.StampSize)
	case segment.PackedVersion:
		return r.reader().Unpack(r.file.ReaderAt, r.seg, p, at)
	}
	if r.lender != nil {
		return r.lender.rd.Read(r.file.ReaderAt, r.seg, p, at)
	}
	fileOff, ok := r.seg.BlockOffset(at, len(p))
	if !ok {
		return r.own.ReadStored(r.file.ReaderAt, r.seg, p, at)
	}
	if _, err := r.file.ReaderAt.ReadAt(p, fileOff); err != nil {
		return r.seg.ReadError(err, at)
	}
	return nil
}

// seekBuffer is the bytes of the scratch space of a search for a sample. One read of it
// holds the lengths of many small samples, and wastes little on a large one.
const seekBuffer = 4_096

// SampleOffset implements domain.RangeReader. It searches from the last sample that it
// found when n is not before it.
func (r *logReader) SampleOffset(n int64) (int64, error) {
	r.live()
	if n < r.sought.n {
		r.sought.n, r.sought.off = 0, 0
	}
	if n == r.sought.n {
		return r.sought.off, nil
	}
	from := int64(r.offset) + r.sought.off
	rd, buf := r.seeker()
	at, err := r.seg.SeekFrom(rd, r.file.ReaderAt, buf, from, uint32(n-r.sought.n))
	if err != nil {
		return 0, err
	}
	off := at - int64(r.offset)
	if off <= r.sought.off || off >= int64(r.size) {
		return 0, errors.Wrapf(place.ErrCorrupt, "sample %d of a range of %d bytes of "+
			"segment %d of key %d starts at %d", n, r.size, r.seg.ID, r.seg.Key, off)
	}
	r.sought.n, r.sought.off = n, off
	return off, nil
}

// CountWithin implements domain.RangeReader.
func (r *logReader) CountWithin(off int64, size telem.Size) (int64, error) {
	r.live()
	from := int64(r.offset) + off
	rd, buf := r.seeker()
	n, err := r.seg.CountWithin(rd, r.file.ReaderAt, buf, from, from+int64(size))
	return int64(n), err
}

// seeker returns the segment reader that a search for a sample reads through, or nil
// when reads are not checked, and the scratch space of the search.
func (r *logReader) seeker() (*segment.Reader, []byte) {
	if r.buf == nil {
		r.buf = make([]byte, seekBuffer)
	}
	if r.lender == nil {
		return nil, r.buf
	}
	return r.lender.rd, r.buf
}

// Search implements domain.RangeReader. An encoded segment answers from its table.
func (r *logReader) Search(
	stamp telem.TimeStamp,
) (lower, upper int64, err error) {
	r.live()
	if !r.seg.Encoded() {
		return domain.SearchStamps(r, telem.Size(r.size), stamp)
	}
	return r.reader().Search(
		r.file.ReaderAt,
		r.seg,
		int64(stamp),
		int64(r.offset)/segment.StampSize,
		int64(r.size)/segment.StampSize,
	)
}

// reader returns the segment reader that r decodes an encoded segment through.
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

// Close implements domain.RangeReader. It gives r back to its pool, so r must not be
// used after it.
func (r *logReader) Close() error {
	r.live()
	if r.lender != nil {
		r.lender.open--
	}
	r.file.Release()
	shared := r.shared
	shared.E.Files.GiveReader(r.own)
	*r = logReader{buf: r.buf}
	shared.readers.Put(r)
	return nil
}

// live panics in a build with invariants when r went back to its pool.
func (r *logReader) live() {
	if invariants.Enabled && r.shared == nil {
		panic("cesium: use of a pointer log range reader after its Close")
	}
}
