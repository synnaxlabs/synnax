// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// earlyValues is the distance between the first samples of two writers of data.
const earlyValues = 1_000_000

// earlyWriter is a writer of a fixed-size and a string channel against a clock that
// other writers stamp. Sample i holds base + i, and its own stamp is the ith stamp of
// the clock from start on, when the clock stamps start.
type earlyWriter struct {
	w           *cesium.Writer
	keys        []cesium.ChannelKey
	start, base int
	// written counts the samples, and asked those of each channel that a commit with no
	// error asked to store.
	written int
	asked   [2]int
	// broken is true once a call failed, so the caller knows that samples are lost.
	broken bool
	// places holds the place of each sample once the first one has a place, and
	// unplaced counts those written before that. A write, a commit, or the Close places
	// them first, and they store as the later ones do. ahead is true while the last
	// sample has no visible stamp.
	places   []earlyPlace
	unplaced int
	ahead    bool
	// between is true when the first sample came after the end of a stretch and before
	// the first stamp of the next one, until a write finds the visible stamp of the
	// sample before it. Close may report the late samples of those writes.
	between bool
	late    int
	// clocks holds, for each written sample, how many writers of the clock had opened
	// by its write.
	clocks []int
}

// earlyPlace is the stamp of a sample: the one at position at of a stretch, which the
// clock can still have to write.
type earlyPlace struct {
	stretch *earlyStretch
	at      int
}

// earlyStretch is the seconds of one stretch of the clock. The first visible ones are
// committed.
type earlyStretch struct {
	seconds []int
	visible int
}

// shows returns true when the stretch holds a visible stamp at position at.
func (s *earlyStretch) shows(at int) bool { return at < s.visible }

// earlyModel writes a clock in stretches, with writers of data that start before, at,
// and after its stamps. A writer of data that is ahead of the clock follows its stamps
// again, into the next stretch too, from the first write that finds the stamp of its
// last sample. The clock can hold later stretches before the first step, as before a
// backfill.
type earlyModel struct {
	rng   *rand.Rand
	db    *cesium.DB
	idx   cesium.ChannelKey
	clock *cesium.Writer
	// stamped is true once the open writer of the clock wrote a stamp.
	stamped bool
	// clocks counts the writers of the clock that opened, and stamper holds the one
	// that stamped each second.
	clocks  int
	stamper map[int]int
	// next is the second that the clock stamps next, clockStart the start of its
	// writer, and reach the first second that its writer still claims. A commit moves
	// that claim past its stamps.
	next, clockStart, reach int
	// stretches holds the stretches of the clock, with those of later first, and cur is
	// the one that the clock stamps.
	stretches []*earlyStretch
	later     []*earlyStretch
	cur       *earlyStretch
	// last is the stretch that the open writer of the clock committed last, and kept
	// the one that the writer before it did, until the open one stamps.
	last, kept      *earlyStretch
	writers, closed []*earlyWriter
	mu              sync.Mutex
	reports         []error
}

// sayf prints a step of the model when the spec fails.
func sayf(format string, args ...any) { GinkgoWriter.Printf(format+"\n", args...) }

// begin starts a new stretch of the clock.
// clockTypes returns the data type of the index of m.
func (m *earlyModel) clockTypes() map[cesium.ChannelKey]telem.DataType {
	return testutil.Types(
		testutil.Channel{Key: m.idx, IsIndex: true, DataType: telem.TimestampT},
	)
}

func (m *earlyModel) begin() {
	m.cur = &earlyStretch{}
	m.stretches = append(m.stretches, m.cur)
}

// ahead returns the first later stretch that the clock has not passed yet, or nil.
func (m *earlyModel) ahead() *earlyStretch {
	for _, s := range m.later {
		if s.seconds[0] >= m.next {
			return s
		}
	}
	return nil
}

// jump moves the next stamp of the clock past the later stretch s, and past each one
// that this puts it in.
func (m *earlyModel) jump(s *earlyStretch) {
	m.next = s.seconds[len(s.seconds)-1] + 1 + m.rng.IntN(3)
	for _, l := range m.later {
		if slices.Contains(l.seconds, m.next) {
			m.jump(l)
			return
		}
	}
}

// locate returns the place of the first sample of w: the visible stamp of its start, or
// else the next stamp of the writer of the clock whose claim holds start. It returns
// false with neither.
func (m *earlyModel) locate(w *earlyWriter) (earlyPlace, bool) {
	for _, s := range m.stretches {
		if at := slices.Index(s.seconds[:s.visible], w.start); at >= 0 {
			return earlyPlace{s, at}, true
		}
	}
	w.ahead = m.clock != nil && m.stamped && m.clockStart <= w.start
	w.between = w.ahead && len(m.cur.seconds) == 0
	return earlyPlace{m.cur, len(m.cur.seconds)}, w.ahead
}

// follow returns the place of the sample after p: the next visible stamp in time, or
// the next one of the same stretch when the clock has none yet, when its writer can
// still stamp before that one, or when its next writer can go on with the stretch.
func (m *earlyModel) follow(w *earlyWriter, p earlyPlace) earlyPlace {
	next := earlyPlace{p.stretch, p.at + 1}
	if w.ahead || next.stretch.shows(next.at) {
		return next
	}
	var after *earlyStretch
	for _, s := range m.stretches {
		if s.visible > 0 && s.seconds[0] > p.stretch.seconds[p.at] &&
			(after == nil || s.seconds[0] < after.seconds[0]) {
			after = s
		}
	}
	if after != nil && p.stretch != m.kept &&
		(m.clock == nil || m.reach > after.seconds[0]) {
		return earlyPlace{after, 0}
	}
	w.ahead = true
	return next
}

// place gives the next n samples of w their places.
func (m *earlyModel) place(w *earlyWriter, n int) {
	if len(w.places) == 0 {
		p, ok := m.locate(w)
		if !ok {
			w.unplaced += n
			return
		}
		w.places = append(w.places, p)
		n += w.unplaced - 1
	} else if last := w.places[len(w.places)-1]; last.stretch.shows(last.at) {
		w.ahead, w.between = false, false
	}
	for range n {
		w.places = append(w.places, m.follow(w, w.places[len(w.places)-1]))
	}
	if w.between {
		w.late = len(w.places)
	}
}

// stores returns true when sample n of w has to store: the clock stamped it where the
// writer placed it, and stamped start at the place of the first sample.
func (m *earlyModel) stores(w *earlyWriter, n int) bool {
	if n < w.late || len(w.places) == 0 {
		return false
	}
	first, p := w.places[0], w.places[n]
	return first.stretch.shows(first.at) && p.stretch.shows(p.at) &&
		first.stretch.seconds[first.at] == w.start
}

// stamp writes up to three stamps of the clock, and commits them two times of three. In
// front of a later stretch with no room, it ends the stretch and jumps past that one.
// With later stretches, skip holds the clock at one write of five, so its next stamp
// leaves a gap.
func (m *earlyModel) stamp(ctx context.Context) {
	GinkgoHelper()
	n := 1 + m.rng.IntN(3)
	for s := m.ahead(); s != nil && m.next+n > s.seconds[0]; s = m.ahead() {
		if len(m.cur.seconds) > 0 {
			m.endStretch(ctx)
		}
		m.jump(s)
	}
	if m.clock == nil {
		m.clock = MustSucceed(m.db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    m.idx,
			Channels: []cesium.ChannelKey{m.idx},
			Start:    telem.TimeStamp(m.next) * telem.SecondTS,
			Types:    m.clockTypes(),
		}))
		m.stamped, m.reach = false, m.next
		m.clocks++
	}
	s := m.cur
	stamps := make([]telem.TimeStamp, n)
	for i := range stamps {
		stamps[i] = telem.TimeStamp(m.next + i)
	}
	held := len(m.later) > 0 && m.rng.IntN(5) == 0
	_, skipped := MustSucceed2(m.clock.Write(
		ctx,
		telem.UnaryFrame(m.idx, telem.NewSeriesSecondsTSV(stamps...)),
		func(cesium.ChannelKey) bool { return held },
	))
	Expect(skipped).To(Equal(held))
	if held {
		sayf("skip holds the clock at %d to %d", m.next, m.next+n-1)
		m.next += n
		return
	}
	if len(s.seconds) == 0 {
		m.clockStart = m.next
	}
	for range n {
		s.seconds = append(s.seconds, m.next)
		m.stamper[m.next] = m.clocks
		m.next++
	}
	m.stamped = true
	m.kept = nil
	if m.rng.IntN(3) > 0 {
		MustSucceed2(m.clock.Commit(ctx, nil))
		s.visible, m.last, m.reach = len(s.seconds), s, m.next
	}
	sayf("the clock stamps to %d, %d of %v visible", m.next-1, s.visible, s.seconds)
}

// endStretch ends the stretch of the clock and keeps its writer open.
func (m *earlyModel) endStretch(ctx context.Context) {
	GinkgoHelper()
	Expect(m.clock.EndDomain(ctx, nil)).To(BeFalse())
	m.cur.visible, m.last, m.reach = len(m.cur.seconds), m.cur, m.next
	sayf("the clock ends its stretch %v", m.cur.seconds)
	m.begin()
}

// end ends the stretch of the clock, or closes its writer, which drops the stamps that
// it did not commit. The next stretch starts up to four seconds later, or past the next
// later stretch.
func (m *earlyModel) end(ctx context.Context) {
	GinkgoHelper()
	if m.clock == nil {
		return
	}
	s := m.cur
	switch {
	case m.rng.IntN(3) == 0:
		Expect(m.clock.Close(ctx)).To(Succeed())
		m.clock = nil
		if m.last != nil {
			m.last, m.kept = nil, m.last
		}
		if s.visible < len(s.seconds) {
			m.next = s.seconds[s.visible]
		}
		s.seconds = s.seconds[:s.visible]
		sayf("the clock closes after %v", s.seconds)
		m.begin()
	case len(s.seconds) > 0:
		m.endStretch(ctx)
	default:
		return
	}
	if s := m.ahead(); s != nil && m.rng.IntN(6) == 0 {
		m.jump(s)
		return
	}
	later := m.ahead()
	m.next += m.rng.IntN(5)
	if later != nil && m.next >= later.seconds[0] {
		m.jump(later)
	}
}

func (m *earlyModel) open(ctx context.Context) {
	GinkgoHelper()
	w := &earlyWriter{
		keys:  []cesium.ChannelKey{GenerateChannelKey(), GenerateChannelKey()},
		start: m.next,
		base:  earlyValues * (len(m.writers) + len(m.closed) + 1),
	}
	switch m.rng.IntN(4) {
	case 0:
		w.start += m.rng.IntN(5)
	case 1:
		w.start = 10 + m.rng.IntN(m.next-9)
	}
	if len(m.later) > 0 && m.rng.IntN(5) == 0 {
		s := m.later[m.rng.IntN(len(m.later))]
		w.start = s.seconds[m.rng.IntN(len(s.seconds))]
	}
	types := m.clockTypes()
	maps.Copy(types, testutil.Types(
		testutil.Channel{Key: w.keys[0], Index: m.idx, DataType: telem.Int64T},
		testutil.Channel{Key: w.keys[1], Index: m.idx, DataType: telem.StringT},
	))
	w.w = MustSucceed(m.db.OpenWriter(ctx, cesium.WriterConfig{
		Groups: []cesium.Group{{
			Index: m.idx,
			Keys:  w.keys,
			SyncClock: func(ctx context.Context) error {
				if m.clock == nil {
					return nil
				}
				return m.clock.Sync(ctx)
			},
		}},
		Start: telem.TimeStamp(w.start) * telem.SecondTS,
		Types: types,
	}))
	m.writers = append(m.writers, w)
	sayf("writer %d opens at %d", w.base/earlyValues, w.start)
}

// fail records that a call of w failed with err, the one error that the clock can
// cause.
func (w *earlyWriter) fail(err error) {
	GinkgoHelper()
	if err != nil {
		Expect(err).To(MatchError(index.ErrDiscontinuous))
		w.broken = true
	}
}

func (m *earlyModel) write(ctx context.Context, w *earlyWriter) {
	GinkgoHelper()
	n := 1 + m.rng.IntN(4)
	fixed, str := make([]int64, n), make([]string, n)
	for i := range n {
		v := w.base + w.written + i
		fixed[i] = int64(v)
		str[i] = strconv.Itoa(v) + strings.Repeat("x", v%5)
	}
	_, _, err := w.w.Write(ctx, telem.MultiFrame(w.keys, []telem.Series{
		telem.NewSeriesV(fixed...), telem.NewSeriesV(str...),
	}), nil)
	m.place(w, n)
	for range n {
		w.clocks = append(w.clocks, m.clocks)
	}
	w.written += n
	sayf("writer %d writes to sample %d: %v", w.base/earlyValues, w.written-1, err)
	w.fail(err)
}

func (m *earlyModel) commit(ctx context.Context, w *earlyWriter) {
	GinkgoHelper()
	skipped := -1
	if m.rng.IntN(4) == 0 {
		skipped = m.rng.IntN(2)
	}
	_, _, err := w.w.Commit(ctx, func(key cesium.ChannelKey) bool {
		return skipped >= 0 && key == w.keys[skipped]
	})
	sayf(
		"writer %d commits %d, skips %d: %v",
		w.base/earlyValues,
		w.written,
		skipped,
		err,
	)
	if w.fail(err); w.broken {
		return
	}
	m.placeEarly(w)
	for i := range w.keys {
		if i != skipped {
			w.asked[i] = w.written
		}
	}
}

// placeEarly places the samples that w wrote before the first one had a place, as a
// commit and a Close do.
func (m *earlyModel) placeEarly(w *earlyWriter) {
	if len(w.places) == 0 && w.unplaced > 0 {
		m.place(w, 0)
	}
}

// backfill gives the clock one or two later stretches, and closes their writer. The
// second starts more than 3 steps after the first, so it does not go on with it.
func (m *earlyModel) backfill(ctx context.Context) {
	GinkgoHelper()
	first := 14 + m.rng.IntN(25)
	for range 1 + m.rng.IntN(2) {
		s := &earlyStretch{visible: 1 + m.rng.IntN(5)}
		stamps := make([]telem.TimeStamp, s.visible)
		for i := range stamps {
			s.seconds = append(s.seconds, first+i)
			stamps[i] = telem.TimeStamp(first + i)
		}
		w := MustSucceed(m.db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    m.idx,
			Channels: []cesium.ChannelKey{m.idx},
			Start:    stamps[0] * telem.SecondTS,
			Types:    m.clockTypes(),
		}))
		MustSucceed2(w.Write(
			ctx, telem.UnaryFrame(m.idx, telem.NewSeriesSecondsTSV(stamps...)), nil,
		))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		m.later = append(m.later, s)
		m.kept = s
		sayf("the clock holds %v", s.seconds)
		first += s.visible + 5 + m.rng.IntN(20)
	}
	m.stretches = slices.Clone(m.later)
	m.begin()
}

// stored returns the samples of each channel of w that db reads, by number, and expects
// each one at its own stamp.
func (m *earlyModel) stored(
	ctx context.Context,
	db *cesium.DB,
	w *earlyWriter,
) [2][]int {
	GinkgoHelper()
	var out [2][]int
	clock := MustSucceed(db.Read(
		ctx,
		(telem.TimeStamp(w.start) * telem.SecondTS).Range(telem.TimeStampMax),
		m.idx,
	)).Get(m.idx)
	stamps := make([]telem.TimeStamp, 0, clock.Len())
	for _, s := range clock.Series {
		stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
	}
	samples := func(tr telem.TimeRange, i int) []int {
		GinkgoHelper()
		var out []int
		fr := MustSucceed(db.Read(ctx, tr, w.keys[i]))
		for _, s := range fr.Get(w.keys[i]).Series {
			if i == 0 {
				for _, v := range s.Unmarshal[int64]() {
					out = append(out, int(v)-w.base)
				}
				continue
			}
			for _, v := range s.Unmarshal[string]() {
				n := MustSucceed(strconv.Atoi(strings.TrimRight(v, "x")))
				Expect(v).To(HaveLen(len(strconv.Itoa(n)) + n%5))
				out = append(out, n-w.base)
			}
		}
		return out
	}
	for i := range w.keys {
		next, after := 0, 0
		for at, stamp := range stamps {
			for _, n := range samples(stamp.SpanRange(telem.Second), i) {
				Expect(stamps[0]).To(Equal(telem.TimeStamp(w.start) * telem.SecondTS))
				// Each sample that dropped before this one had one of the stamps that
				// this one passed. A writer of the clock that opened after the write
				// can add more, in
				// front of a stamp that was there before it.
				passed, known := stamps[next:at], 0
				opened := max(w.clocks[n], m.stamper[int(stamp/telem.SecondTS)])
				for _, p := range passed {
					if m.stamper[int(p/telem.SecondTS)] <= opened {
						known++
					}
				}
				Expect(n-after).To(
					And(BeNumerically(">=", known), BeNumerically("<=", len(passed))),
					"sample %d of channel %d at %d", n, i, stamp/telem.SecondTS,
				)
				next, after = at+1, n+1
				out[i] = append(out[i], n)
			}
		}
		Expect(samples(telem.TimeRangeMax, i)).To(Equal(out[i]))
	}
	return out
}

// close closes the writer of data at position at, and expects that each sample that a
// commit asked for reads at its stamp, or that the Close counts it. A sample that the
// clock stamped at its place has to read.
func (m *earlyModel) close(ctx context.Context, at int) {
	GinkgoHelper()
	w := m.writers[at]
	m.writers = slices.Delete(m.writers, at, at+1)
	m.closed = append(m.closed, w)
	m.mu.Lock()
	m.reports = nil
	m.mu.Unlock()
	err := w.w.Close(ctx)
	if !w.broken {
		m.placeEarly(w)
	}
	sayf("writer %d closes, asked %v: %v", w.base/earlyValues, w.asked, err)
	stored := m.stored(ctx, m.db, w)
	if w.broken {
		Expect(err).To(MatchError(index.ErrDiscontinuous))
		return
	}
	var lost [2]int
	for i := range w.keys {
		for n := range w.asked[i] {
			if slices.Contains(stored[i], n) {
				continue
			}
			lost[i]++
			Expect(m.stores(w, n)).To(
				BeFalse(), "channel %d lost sample %d, which the clock stamped", i, n,
			)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	Expect(m.reports).To(BeEmpty())
	if max(lost[0], lost[1]) == 0 {
		Expect(err).ToNot(HaveOccurred())
		return
	}
	want := map[cesium.ChannelKey]int{}
	for i, key := range w.keys {
		if lost[i] > 0 {
			want[key] = lost[i]
		}
	}
	Expect(droppedCounts(err)).To(Equal(want))
}

// droppedCounts returns the count of dropped samples that report names for each
// channel.
func droppedCounts(report error) map[cesium.ChannelKey]int {
	GinkgoHelper()
	Expect(report).To(MatchError(cesium.ErrSamplesDropped))
	// The report holds one error for each channel that lost samples, or that error
	// alone when one channel lost samples.
	members := errors.UnwrapMulti(report)
	if members == nil {
		members = []error{report}
	}
	counts := make(map[cesium.ChannelKey]int, len(members))
	for _, member := range members {
		var chErr cesium.ChannelError
		Expect(errors.As(member, &chErr)).To(BeTrue(), "%v names no channel", member)
		Expect(chErr.Err).To(MatchError(cesium.ErrSamplesDropped))
		Expect(counts).ToNot(HaveKey(chErr.Key), "channel %d twice", chErr.Key)
		var n int
		MustSucceed(fmt.Sscanf(chErr.Err.Error(), "count %d:", &n))
		counts[chErr.Key] = n
	}
	return counts
}

// step takes one step of the model.
func (m *earlyModel) step(ctx context.Context) {
	GinkgoHelper()
	n := m.rng.IntN(20)
	if len(m.writers) == 0 || (len(m.writers) < 2 && n == 0) {
		m.open(ctx)
		return
	}
	at := m.rng.IntN(len(m.writers))
	w := m.writers[at]
	switch {
	case n < 4:
		m.stamp(ctx)
	case n < 6:
		m.end(ctx)
	case n < 11 && !w.broken:
		m.write(ctx, w)
	case n < 15 && !w.broken:
		m.commit(ctx, w)
	case n == 15 && !w.broken:
		w.fail(w.w.Sync(ctx))
	case n == 16 && m.clock != nil:
		Expect(m.clock.Sync(ctx)).To(Succeed())
	case n == 17:
		m.stored(ctx, m.db, w)
	case n > 17 || w.broken:
		m.close(ctx, at)
	}
}

var _ = Describe("Check: writers of data that write before their clock does", func() {
	const sequences = 256
	entries := make([]TableEntry, 0, 2*sequences)
	for sequence := range uint64(2 * sequences) {
		name := fmt.Sprintf("sequence %d", sequence)
		if sequence >= sequences {
			name += ", before later stretches of the clock"
		}
		entries = append(entries, Entry(name, sequence))
	}
	DescribeTable(
		"Should store each sample that a commit asked for at its own stamp, or "+
			"report it",
		func(ctx SpecContext, sequence uint64) {
			fs := xfs.NewMem()
			m := &earlyModel{
				rng:  rand.New(rand.NewPCG(sequence, 11236)),
				idx:  GenerateChannelKey(),
				next: 10,

				stamper: map[int]int{},
			}
			m.begin()
			open := func() (*cesium.DB, func()) {
				GinkgoHelper()
				db := MustSucceed(cesium.Open(
					ctx,
					"",
					cesium.WithFS(fs), heldIdentity(fs),
					cesium.WithPointerLog(),
					cesium.WithLogFileSize(minLogFileSize),
					cesium.WithFileSizeCap([]telem.Size{16, 48, 200}[sequence%3]),
					cesium.WithErrorHandler(func(err error) {
						m.mu.Lock()
						defer m.mu.Unlock()
						m.reports = append(m.reports, err)
					}),
				))
				stop := StartRun(db.Run)
				return db, func() {
					GinkgoHelper()
					stop()
					Expect(db.Close(ctx)).To(Succeed())
				}
			}
			db, closeDB := open()
			m.db = db
			if sequence >= sequences {
				m.backfill(ctx)
			}
			for range 120 {
				m.step(ctx)
			}
			for len(m.writers) > 0 {
				if m.rng.IntN(2) == 0 {
					m.end(ctx)
				}
				m.close(ctx, m.rng.IntN(len(m.writers)))
			}
			if m.clock != nil {
				Expect(m.clock.Close(ctx)).To(Succeed())
			}
			read := func(db *cesium.DB) [][2][]int {
				out := make([][2][]int, 0, len(m.closed))
				for _, w := range m.closed {
					out = append(out, m.stored(ctx, db, w))
				}
				return out
			}
			want := read(db)
			closeDB()
			db, closeDB = open()
			Expect(read(db)).To(Equal(want))
			closeDB()
		},
		entries,
	)
})
