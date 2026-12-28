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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// stretchSpan is the time of each session of the stretch engine. A session spreads its
// samples over its span, so the next session starts at most 2 of its steps after its
// last stamp.
const stretchSpan = telem.TimeSpan(1 << 21)

// stretchEngine is the takeover engine with each session spread over its span, so each
// session continues the stretch of the one before when that one closed clean. Each
// fourth session from the first closes with a sample it did not commit, so the session
// after it takes a new number.
type stretchEngine struct {
	*takeoverEngine
	read cesium.Frame
}

func openStretchEngine(
	ack crash.Ack,
) func(context.Context, xfs.FS) (crash.Engine, error) {
	return func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
		e, err := newTakeoverEngine(ctx, fs, ack)
		if err != nil {
			return nil, err
		}
		return &stretchEngine{takeoverEngine: e}, nil
	}
}

func (e *stretchEngine) Commit(
	ctx context.Context,
	r crash.Record,
	_ crash.Ack,
) (crash.Ack, error) {
	if r.ID%3 == 0 {
		if err := e.reopen(ctx); err != nil {
			return 0, err
		}
	}
	if e.db == nil {
		return 0, cesium.ErrDBClosed
	}
	stamps := stretchStamps(r.ID, len(r.Payload))
	w, err := e.db.OpenWriter(ctx, cesium.WriterConfig{
		Start:    stamps[0],
		Channels: takeoverKeys,
		Clock:    takeoverClock,
		Types:    takeoverTypes,
	})
	if err != nil {
		return 0, err
	}
	if _, _, err = w.Write(ctx, stretchFrame(stamps, r.Payload), nil); err == nil {
		_, _, err = w.Commit(ctx, nil)
	}
	if err == nil && r.ID%4 == 1 {
		after := []telem.TimeStamp{stamps[len(stamps)-1] + 1}
		_, _, err = w.Write(ctx, stretchFrame(after, r.Payload[:1]), nil)
	}
	if err = errors.Join(err, w.Close(ctx)); err != nil {
		return 0, err
	}
	return e.ack, nil
}

// Recovered reads each record's span of the three channels. A record whose channels do
// not agree comes back with no payload, so the harness sees a wrong payload.
func (e *stretchEngine) Recovered(ctx context.Context) ([]crash.Record, error) {
	fr, err := e.db.Read(ctx, telem.TimeRangeMax, takeoverKeys...)
	if err != nil {
		return nil, err
	}
	e.read = fr
	var records []crash.Record
	stamps, _, _ := columns(fr)
	for _, stamp := range stamps {
		id := uint64(stamp / telem.TimeStamp(stretchSpan))
		if n := len(records); n == 0 || records[n-1].ID != id {
			records = append(records, crash.Record{ID: id})
		}
	}
	for i := range records {
		start := telem.TimeStamp(records[i].ID) * telem.TimeStamp(stretchSpan)
		tr := start.Range(start + telem.TimeStamp(stretchSpan))
		if fr, err = e.db.Read(ctx, tr, takeoverKeys...); err != nil {
			return nil, err
		}
		stamps, data, text := columns(fr)
		if len(data) > 0 &&
			slices.Equal(stamps, stretchStamps(records[i].ID, len(data))) &&
			slices.Equal(text, texts(data)) {
			records[i].Payload = data
		}
	}
	return records, nil
}

// Audit checks the alignments of what Recovered read. Each data channel takes the
// alignment of the clock at each stamp, and the samples of each number hold its indexes
// from 0 in the order of their stamps.
func (e *stretchEngine) Audit(context.Context) error {
	clock := alignments(e.read, takeoverClock)
	for _, key := range takeoverKeys[1:] {
		if !slices.Equal(alignments(e.read, key), clock) {
			return errors.Newf("channel %d takes other alignments than its clock", key)
		}
	}
	next := make(map[uint32]uint32)
	for _, a := range clock {
		if want := next[a.DomainIndex()]; a.SampleIndex() != want {
			return errors.Newf("alignment %s is not at index %d of its number", a, want)
		}
		next[a.DomainIndex()]++
	}
	return nil
}

// stretchStamps returns n stamps spread over the span of record id.
func stretchStamps(id uint64, n int) []telem.TimeStamp {
	start := telem.TimeStamp(id) * telem.TimeStamp(stretchSpan)
	step := telem.TimeStamp(stretchSpan) / telem.TimeStamp(n)
	stamps := make([]telem.TimeStamp, n)
	for i := range stamps {
		stamps[i] = start + telem.TimeStamp(i)*step
	}
	return stamps
}

// stretchFrame holds data on the takeover channels at stamps, with a string per byte on
// the text channel.
func stretchFrame(stamps []telem.TimeStamp, data []byte) cesium.Frame {
	return telem.MultiFrame(takeoverKeys, []telem.Series{
		telem.NewSeries(slices.Clone(stamps)),
		telem.NewSeries(slices.Clone(data)),
		telem.NewSeries(texts(data)),
	})
}

// seconds returns a stamp at each of secs seconds.
func seconds(secs ...int) []telem.TimeStamp {
	stamps := make([]telem.TimeStamp, len(secs))
	for i, s := range secs {
		stamps[i] = telem.TimeStamp(s) * telem.SecondTS
	}
	return stamps
}

// everySecond returns a stamp at each second from first to last.
func everySecond(first, last int) []telem.TimeStamp {
	secs := make([]int, 0, last-first+1)
	for s := first; s <= last; s++ {
		secs = append(secs, s)
	}
	return seconds(secs...)
}

// alignments returns the alignment of each sample of key in fr.
func alignments(fr cesium.Frame, key cesium.ChannelKey) []telem.Alignment {
	var out []telem.Alignment
	for _, s := range fr.Get(key).Series {
		for i := range s.Len() {
			out = append(out, s.Alignment.AddSamples(uint32(i)))
		}
	}
	return out
}

// stretch returns the alignments of n samples of number from index first.
func stretch(number, first uint32, n int) []telem.Alignment {
	out := make([]telem.Alignment, n)
	for i := range out {
		out[i] = telem.NewAlignment(number, first+uint32(i))
	}
	return out
}

// aligned returns the alignments of the clock samples of fr. It fails the spec when a
// data channel of fr does not take the alignments of the clock.
func aligned(fr cesium.Frame) []telem.Alignment {
	GinkgoHelper()
	clock := alignments(fr, takeoverClock)
	for _, key := range takeoverKeys[1:] {
		Expect(alignments(fr, key)).To(Equal(clock), "channel %d", key)
	}
	return clock
}

// written writes fr in a new writer from start, commits it, closes the writer, and
// returns the alignments that Write gave the clock.
func written(
	ctx context.Context,
	db *cesium.DB,
	start telem.TimeStamp,
	fr cesium.Frame,
) []telem.Alignment {
	GinkgoHelper()
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Start:    start,
		Channels: takeoverKeys,
		Clock:    takeoverClock,
		Types:    takeoverTypes,
	}))
	live, _ := MustSucceed2(w.Write(ctx, fr, nil))
	MustSucceed2(w.Commit(ctx, nil))
	Expect(w.Close(ctx)).To(Succeed())
	return aligned(live)
}

// stretchSession writes a sample at each of stamps as written does.
func stretchSession(
	ctx context.Context,
	db *cesium.DB,
	stamps []telem.TimeStamp,
) []telem.Alignment {
	GinkgoHelper()
	return written(ctx, db, stamps[0], stretchFrame(stamps, make([]byte, len(stamps))))
}

// openAt opens a writer on the takeover channels from second at.
func openAt(ctx context.Context, db *cesium.DB, at int) *cesium.Writer {
	GinkgoHelper()
	return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Start:    telem.TimeStamp(at) * telem.SecondTS,
		Channels: takeoverKeys,
		Clock:    takeoverClock,
		Types:    takeoverTypes,
	}))
}

// writeSpan writes a sample at each second from first to last in w, and returns the
// alignments that Write gave the clock.
func writeSpan(
	ctx context.Context,
	w *cesium.Writer,
	first, last int,
) []telem.Alignment {
	GinkgoHelper()
	stamps := everySecond(first, last)
	fr := stretchFrame(stamps, make([]byte, len(stamps)))
	live, _ := MustSucceed2(w.Write(ctx, fr, nil))
	return aligned(live)
}

// stored returns the alignments of the clock samples that db holds, and fails the spec
// as aligned does.
func stored(ctx context.Context, db *cesium.DB) []telem.Alignment {
	GinkgoHelper()
	return aligned(MustSucceed(db.Read(ctx, telem.TimeRangeMax, takeoverKeys...)))
}

// started fails the spec unless a starts a new stretch with a number other than each of
// numbers.
func started(a []telem.Alignment, numbers ...uint32) {
	GinkgoHelper()
	Expect(numbers).NotTo(ContainElement(a[0].DomainIndex()))
	Expect(a).To(Equal(stretch(a[0].DomainIndex(), 0, len(a))))
}

var _ = Describe("Stretch check", func() {
	// open opens the takeover engine on a new memory file system until the spec ends.
	open := func(ctx context.Context) *takeoverEngine {
		GinkgoHelper()
		e := MustSucceed(newTakeoverEngine(ctx, xfs.NewMem(), crash.Durable))
		DeferCleanup(e.Close)
		return e
	}

	It("Should continue the stretch of a clean session in the next session on its "+
		"clock, in one read series per channel", func(ctx SpecContext) {
		e := open(ctx)
		first := stretchSession(ctx, e.db, everySecond(1, 10))
		n := first[0].DomainIndex()
		Expect(first).To(Equal(stretch(n, 0, 10)))
		Expect(
			stretchSession(ctx, e.db, everySecond(11, 13)),
		).To(Equal(stretch(n, 10, 3)))
		fr := MustSucceed(e.db.Read(ctx, telem.TimeRangeMax, takeoverKeys...))
		Expect(aligned(fr)).To(Equal(stretch(n, 0, 13)))
		for _, key := range takeoverKeys {
			Expect(fr.Get(key).Series).To(HaveLen(1))
		}
	})

	DescribeTable(
		"Should continue a stretch only in a session that starts less than 1.5 of "+
			"its smallest steps after its last stamp",
		func(
			ctx SpecContext,
			stamps []telem.TimeStamp,
			next telem.TimeStamp,
			continued bool,
		) {
			e := open(ctx)
			first := stretchSession(ctx, e.db, stamps)
			n := first[0].DomainIndex()
			second := stretchSession(ctx, e.db, []telem.TimeStamp{next, next + 1})
			if continued {
				Expect(second).To(Equal(stretch(n, uint32(len(stamps)), 2)))
			} else {
				started(second, n)
			}
			Expect(stored(ctx, e.db)).To(Equal(append(first, second...)))
		},
		Entry("half a step after", everySecond(1, 10), 10500*telem.MillisecondTS, true),
		Entry("1 step after", everySecond(1, 10), 11*telem.SecondTS, true),
		Entry(
			"a tick less than 1.5 steps after",
			everySecond(1, 10),
			11500*telem.MillisecondTS-1,
			true,
		),
		Entry("1.5 steps after", everySecond(1, 10), 11500*telem.MillisecondTS, false),
		Entry(
			"a short step after a long last step",
			seconds(1, 2, 3, 10),
			11*telem.SecondTS,
			true,
		),
		Entry("a long last step after", seconds(1, 2, 3, 10), 17*telem.SecondTS, false),
		Entry(
			"a long step after a short last step",
			seconds(2, 4, 6, 9, 10),
			12*telem.SecondTS,
			false,
		),
	)

	It("Should take a new number in the session after one that closes with samples it "+
		"did not commit", func(ctx SpecContext) {
		e := open(ctx)
		w := openAt(ctx, e.db, 1)
		first := writeSpan(ctx, w, 1, 10)
		MustSucceed2(w.Commit(ctx, nil))
		writeSpan(ctx, w, 11, 12)
		Expect(w.Close(ctx)).To(Succeed())
		second := stretchSession(ctx, e.db, everySecond(13, 14))
		started(second, first[0].DomainIndex())
		Expect(stored(ctx, e.db)).To(Equal(append(first, second...)))
	})

	It("Should take a new number in the session after one that ends its stretch last",
		func(ctx SpecContext) {
			e := open(ctx)
			w := openAt(ctx, e.db, 1)
			first := writeSpan(ctx, w, 1, 10)
			Expect(w.EndDomain(ctx, nil)).To(BeFalse())
			Expect(w.Close(ctx)).To(Succeed())
			second := stretchSession(ctx, e.db, everySecond(11, 12))
			started(second, first[0].DomainIndex())
			Expect(stored(ctx, e.db)).To(Equal(append(first, second...)))
		})

	It("Should continue the stretch that a session starts after it ends one", func(
		ctx SpecContext,
	) {
		e := open(ctx)
		w := openAt(ctx, e.db, 1)
		first := writeSpan(ctx, w, 1, 5)
		Expect(w.EndDomain(ctx, nil)).To(BeFalse())
		second := writeSpan(ctx, w, 6, 10)
		started(second, first[0].DomainIndex())
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		n := second[0].DomainIndex()
		third := stretchSession(ctx, e.db, everySecond(11, 12))
		Expect(third).To(Equal(stretch(n, 5, 2)))
		Expect(stored(ctx, e.db)).To(Equal(slices.Concat(first, second, third)))
	})

	It("Should take a new number at the first session after a reopen, and continue it "+
		"in the next session", func(ctx SpecContext) {
		e := open(ctx)
		first := stretchSession(ctx, e.db, everySecond(1, 10))
		Expect(e.reopen(ctx)).To(Succeed())
		second := stretchSession(ctx, e.db, everySecond(11, 12))
		started(second, first[0].DomainIndex())
		third := stretchSession(ctx, e.db, everySecond(13, 14))
		Expect(third).To(Equal(stretch(second[0].DomainIndex(), 2, 2)))
		Expect(stored(ctx, e.db)).To(Equal(slices.Concat(first, second, third)))
	})

	It("Should take a new number in a session before the last stamp of the clock, and "+
		"in the session after it at the end of the clock", func(ctx SpecContext) {
		e := open(ctx)
		first := stretchSession(ctx, e.db, everySecond(100, 110))
		back := stretchSession(ctx, e.db, everySecond(10, 20))
		started(back, first[0].DomainIndex())
		next := stretchSession(ctx, e.db, everySecond(111, 112))
		started(next, first[0].DomainIndex(), back[0].DomainIndex())
		Expect(stored(ctx, e.db)).To(Equal(slices.Concat(back, first, next)))
	})

	It("Should take numbers at the first two sessions of a loop of one-sample "+
		"sessions only", func(ctx SpecContext) {
		e := open(ctx)
		live := make([]telem.Alignment, 0, 10)
		for s := 1; s <= 10; s++ {
			live = append(live, stretchSession(ctx, e.db, seconds(s))...)
		}
		first, second := live[0].DomainIndex(), live[1].DomainIndex()
		Expect(second).NotTo(Equal(first))
		Expect(live).To(Equal(append(stretch(first, 0, 1), stretch(second, 0, 9)...)))
		Expect(stored(ctx, e.db)).To(Equal(live))
	})

	It("Should take a new number in the session after one whose close fails a sync",
		func(ctx SpecContext) {
			failing := &atomic.Bool{}
			fs := failWhile(xfs.NewMem(), segmentSync, failing, syscall.EIO)
			e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable))
			DeferCleanup(e.Close)
			w := openAt(ctx, e.db, 1)
			first := writeSpan(ctx, w, 1, 10)
			MustSucceed2(w.Commit(ctx, nil))
			failing.Store(true)
			Expect(w.Close(ctx)).To(MatchError(syscall.EIO))
			failing.Store(false)
			second := stretchSession(ctx, e.db, everySecond(11, 12))
			started(second, first[0].DomainIndex())
			Expect(stored(ctx, e.db)).To(Equal(second))
		})

	It("Should take a new number in the session after one that fails a sync, though "+
		"the session before that closed clean", func(ctx SpecContext) {
		failing := &atomic.Bool{}
		fs := failWhile(xfs.NewMem(), segmentSync, failing, syscall.EIO)
		e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable))
		DeferCleanup(e.Close)
		first := stretchSession(ctx, e.db, everySecond(1, 10))
		w := openAt(ctx, e.db, 50)
		writeSpan(ctx, w, 50, 60)
		MustSucceed2(w.Commit(ctx, nil))
		failing.Store(true)
		Expect(w.Close(ctx)).To(MatchError(syscall.EIO))
		failing.Store(false)
		third := stretchSession(ctx, e.db, everySecond(11, 12))
		started(third, first[0].DomainIndex())
		Expect(stored(ctx, e.db)).To(Equal(append(first, third...)))
	})

	It("Should take a new number in the session after one whose Sync fails before its "+
		"close", func(ctx SpecContext) {
		failing := &atomic.Bool{}
		fs := failWhile(xfs.NewMem(), segmentSync, failing, syscall.EIO)
		e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable))
		DeferCleanup(e.Close)
		w := openAt(ctx, e.db, 1)
		first := writeSpan(ctx, w, 1, 10)
		MustSucceed2(w.Commit(ctx, nil))
		failing.Store(true)
		Expect(w.Sync(ctx)).To(MatchError(syscall.EIO))
		failing.Store(false)
		Expect(w.Close(ctx)).To(MatchError(syscall.EIO))
		second := stretchSession(ctx, e.db, everySecond(11, 12))
		started(second, first[0].DomainIndex())
		Expect(stored(ctx, e.db)).To(Equal(second))
	})

	It("Should take a stored number in the session after an unstored one", func(
		ctx SpecContext,
	) {
		e := open(ctx)
		w := MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
			Start:    telem.SecondTS,
			Channels: takeoverKeys,
			Clock:    takeoverClock,
			Types:    takeoverTypes,
			Unstored: true,
		}))
		streamed := writeSpan(ctx, w, 1, 10)
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(streamed[0].DomainIndex()).To(BeNumerically(">=", telem.LeadingDomain))
		second := stretchSession(ctx, e.db, everySecond(11, 12))
		started(second, streamed[0].DomainIndex())
		Expect(second[0].DomainIndex()).To(BeNumerically("<", telem.LeadingDomain))
		Expect(stored(ctx, e.db)).To(Equal(second))
	})

	It("Should take no number at a segment roll inside a stretch", func(
		ctx SpecContext,
	) {
		fs := xfs.NewMem()
		capped := func() cesium.Option { return cesium.WithFileSizeCap(telem.Megabyte) }
		e := MustSucceed(newTakeoverEngine(ctx, fs, crash.Durable, capped))
		DeferCleanup(e.Close)
		text := strings.Repeat("x", 200_000)
		// The first session passes the cap, so the second starts a new text segment.
		live := make([]telem.Alignment, 0, 8)
		for _, stamps := range [][]telem.TimeStamp{everySecond(1, 6), everySecond(7, 8)} {
			column := make([]string, len(stamps))
			for i := range column {
				column[i] = text
			}
			fr := telem.MultiFrame(takeoverKeys, []telem.Series{
				telem.NewSeries(stamps),
				telem.NewSeries(make([]byte, len(stamps))),
				telem.NewSeries(column),
			})
			live = append(live, written(ctx, e.db, stamps[0], fr)...)
		}
		Expect(segments(fs, takeoverText)).To(HaveLen(2))
		Expect(live).To(Equal(stretch(live[0].DomainIndex(), 0, 8)))
		Expect(stored(ctx, e.db)).To(Equal(live))
	})

	It("Should keep the stretch of each clock while sessions on other clocks run at "+
		"once", func(ctx SpecContext) {
		e := open(ctx)
		const clocks = 8
		keys := make([][]cesium.ChannelKey, clocks)
		for c := range keys {
			clock := cesium.ChannelKey(200 + 2*c)
			keys[c] = []cesium.ChannelKey{clock, clock + 1}
		}
		live := make([][]telem.Alignment, clocks)
		var wg sync.WaitGroup
		for c := range keys {
			wg.Go(func() {
				defer GinkgoRecover()
				for s := 1; s <= 6; s++ {
					at := telem.TimeStamp(s) * telem.SecondTS
					w := MustSucceed(e.db.OpenWriter(ctx, cesium.WriterConfig{
						Start:    at,
						Channels: keys[c],
						Clock:    keys[c][0],
						Types: testutil.Types(
							testutil.Channel{
								Key:      keys[c][0],
								IsIndex:  true,
								DataType: telem.TimestampT,
							},
							testutil.Channel{
								Key:      keys[c][1],
								Index:    keys[c][0],
								DataType: telem.Uint8T,
							},
						),
					}))
					fr := telem.MultiFrame(keys[c], []telem.Series{
						telem.NewSeriesV(at),
						telem.NewSeriesV[uint8](1),
					})
					fr, _ = MustSucceed2(w.Write(ctx, fr, nil))
					MustSucceed2(w.Commit(ctx, nil))
					Expect(w.Close(ctx)).To(Succeed())
					live[c] = append(live[c], alignments(fr, keys[c][0])...)
				}
			})
		}
		wg.Wait()
		numbers := make([]uint32, 0, 2*len(live))
		for c := range live {
			first, second := live[c][0].DomainIndex(), live[c][1].DomainIndex()
			want := append(stretch(first, 0, 1), stretch(second, 0, 5)...)
			Expect(live[c]).To(Equal(want))
			numbers = append(numbers, first, second)
		}
		slices.Sort(numbers)
		Expect(slices.Compact(numbers)).To(HaveLen(2 * clocks))
	})

	It("Should continue the stretch of each clean session of the crash workload",
		func(ctx SpecContext) {
			e := &stretchEngine{takeoverEngine: open(ctx)}
			records := make([]crash.Record, 8)
			for i := range records {
				records[i] = takeoverRecord(uint64(i + 1))
				MustSucceed(e.Commit(ctx, records[i], crash.Durable))
			}
			Expect(e.Recovered(ctx)).To(Equal(records))
			Expect(e.Audit(ctx)).To(Succeed())
			// Sessions 1 and 5 leave a sample uncommitted, and the DB reopens before
			// sessions 3 and 6, so sessions 1, 2, 3, and 6 take numbers.
			numbers := make(set.Set[uint32])
			for _, a := range alignments(e.read, takeoverClock) {
				numbers.Add(a.DomainIndex())
			}
			Expect(numbers).To(HaveLen(4))
		})
})

// Each entry holds on the pointer log when each session continues the stretch of the
// one before it, unless that one closed with uncommitted samples or the DB reopened.
// Reads check no segment byte by default, so Mixed, whose read faults can give back a
// wrong block, is left out.
var _ = DescribeTable("Stretch crash check",
	func(ctx SpecContext, ack crash.Ack, profile crash.Profile, ordered bool) {
		MustSucceed(crash.Run(ctx, crash.Config{
			Open:           openStretchEngine(ack),
			Commits:        8,
			Stride:         1,
			Profile:        profile,
			EntriesOrdered: ordered,
			Corrupt: func(err error) bool {
				return errors.Is(err, place.ErrCorrupt)
			},
		}))
	},
	Entry("Durable, Strict", crash.Durable, crash.Strict, false),
	Entry("Durable, SyncErrors", crash.Durable, crash.SyncErrors, false),
	Entry("Durable, FullDisk", crash.Durable, crash.FullDisk, false),
	Entry("Durable, Partial", crash.Durable, crash.Partial, false),
	Entry("Durable, Partial, ordered", crash.Durable, crash.Partial, true),
	Entry("Visible, Partial", crash.Visible, crash.Partial, false),
)
