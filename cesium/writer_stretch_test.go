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
	"path"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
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

// stampLists holds the stamps of each stretch, or of each session.
type stampLists [][]telem.TimeStamp

// clockSession is one writer of a clock and its data channels.
type clockSession struct {
	// reopen opens the DB again before the session.
	reopen bool
	// start is the start of the writer. Zero is its first stamp.
	start telem.TimeStamp
	// writes holds the stamps of each Write. The writer ends its stretch at a nil one.
	writes stampLists
	// uncommitted holds the stamps of a Write after the last Commit.
	uncommitted       []telem.TimeStamp
	bounded, unstored bool
}

// stampedSeries returns a sample of type t for each of stamps, which sampleStamps reads
// back. Types of 1 and 16 bytes hold only a stamp of whole seconds below 256.
func stampedSeries(t telem.DataType, width int, stamps []telem.TimeStamp) telem.Series {
	if t == telem.StringT {
		texts := make([]string, len(stamps))
		for i, s := range stamps {
			texts[i] = fmt.Sprintf("%0*d", width, s)
		}
		return telem.NewSeries(texts)
	}
	if t.Density() == telem.Bit64 {
		s := telem.NewSeries(stamps)
		s.DataType = t
		return s
	}
	size := int(t.Density())
	data := make([]byte, size*len(stamps))
	for i, s := range stamps {
		data[size*i] = byte(s / telem.SecondTS)
	}
	return telem.Series{DataType: t, Data: data}
}

// sampleStamps returns the stamp that each sample of s holds.
func sampleStamps(s telem.Series) []telem.TimeStamp {
	GinkgoHelper()
	stamps := make([]telem.TimeStamp, s.Len())
	if s.DataType == telem.StringT {
		for i, v := range s.Unmarshal[string]() {
			stamps[i] = telem.TimeStamp(MustSucceed(strconv.Atoi(v)))
		}
		return stamps
	}
	if s.DataType.Density() == telem.Bit64 {
		s.DataType = telem.TimestampT
		return s.Unmarshal[telem.TimeStamp]()
	}
	for i := range stamps {
		at := i * int(s.DataType.Density())
		stamps[i] = telem.TimeStamp(s.Data[at]) * telem.SecondTS
	}
	return stamps
}

var _ = Describe("Writer stretches", func() {
	var (
		fs   xfs.FS
		db   *cesium.DB
		stop func()
		// narrow holds one byte a sample, and wide 16.
		idx, data, text, narrow, wide cesium.ChannelKey

		types map[cesium.ChannelKey]telem.DataType
		// keys holds the channels that a writer writes and a read reads.
		keys []cesium.ChannelKey
		// width is the least length of a sample of text.
		width int
		// returned holds the alignment that Write returned for each stamp that a writer
		// stored.
		returned map[telem.TimeStamp]telem.Alignment
	)
	// Ginkgo keeps these vars until the suite ends, with the files of the last DB.
	BeforeEach(func() { DeferCleanup(func() { fs, db, stop = nil, nil, nil }) })
	open := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		db = MustOpenContext(cesium.Open(ctx, "", append(
			[]cesium.Option{
				cesium.WithFS(fs), heldIdentity(fs),
				cesium.WithLogFileSize(minLogFileSize),
			},
			opts...,
		)...))
		stop = StartRun(db.Run)
	}
	reopen := func(ctx context.Context, opts ...cesium.Option) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx, opts...)
	}
	BeforeEach(func(ctx SpecContext) {
		fs, returned = xfs.NewMem(), make(map[telem.TimeStamp]telem.Alignment)
		open(ctx)
		idx, data, text = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		narrow, wide = GenerateChannelKey(), GenerateChannelKey()
		keys, width = []cesium.ChannelKey{idx, data, text}, 1
		types = map[cesium.ChannelKey]telem.DataType{
			idx:    telem.TimestampT,
			data:   telem.Int64T,
			text:   telem.StringT,
			narrow: telem.Uint8T,
			wide:   telem.UUIDT,
		}
	})
	second := func(n telem.TimeStamp) telem.TimeStamp { return n * telem.SecondTS }
	// frame holds a sample of each of keys at each of stamps.
	frame := func(stamps ...telem.TimeStamp) cesium.Frame {
		series := make([]telem.Series, len(keys))
		for i, k := range keys {
			series[i] = stampedSeries(types[k], width, stamps)
		}
		return telem.MultiFrame(keys, series)
	}
	// alignmentsOf returns the alignment of each stamp of the clock in fr, and checks
	// that each data sample has the alignment of its stamp.
	alignmentsOf := func(fr cesium.Frame) map[telem.TimeStamp]telem.Alignment {
		GinkgoHelper()
		of := make(map[telem.TimeStamp]telem.Alignment)
		for _, k := range keys {
			for _, s := range fr.Get(k).Series {
				for i, stamp := range sampleStamps(s) {
					a := s.Alignment.AddSamples(uint32(i))
					if k == idx {
						of[stamp] = a
						continue
					}
					Expect(a).To(Equal(of[stamp]), "%s at %d", types[k], stamp)
				}
			}
		}
		return of
	}
	storedAlignments := func(ctx context.Context) map[telem.TimeStamp]telem.Alignment {
		GinkgoHelper()
		return alignmentsOf(MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...)))
	}
	// storedStamps returns the stamp that each stored sample of key holds, in order.
	storedStamps := func(ctx context.Context, key cesium.ChannelKey) []telem.TimeStamp {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
		stamps := make([]telem.TimeStamp, 0, fr.Len())
		for _, s := range fr.RawSeries() {
			stamps = append(stamps, sampleStamps(s)...)
		}
		return stamps
	}
	write := func(ctx context.Context, w *cesium.Writer, stamps ...telem.TimeStamp) {
		GinkgoHelper()
		fr, _ := MustSucceed2(w.Write(ctx, frame(stamps...), nil))
		for _, k := range keys {
			Expect(fr.Get(k).Len()).
				To(Equal(int64(len(stamps))), "samples of %s", types[k])
		}
		maps.Copy(returned, alignmentsOf(fr))
	}
	// lose drops stamps, which their writer never stored, from returned.
	lose := func(stamps ...telem.TimeStamp) {
		for _, stamp := range stamps {
			delete(returned, stamp)
		}
	}
	commit := func(ctx context.Context, w *cesium.Writer, stamps ...telem.TimeStamp) {
		GinkgoHelper()
		write(ctx, w, stamps...)
		MustSucceed2(w.Commit(ctx, nil))
	}
	// writer opens a writer with cfg on the clock and on keys.
	writer := func(ctx context.Context, cfg cesium.WriterConfig) *cesium.Writer {
		GinkgoHelper()
		cfg.Types, cfg.Channels, cfg.Clock = types, keys, idx
		return MustSucceed(db.OpenWriter(ctx, cfg))
	}
	// play plays s in one writer, then commits and closes.
	play := func(ctx context.Context, s clockSession) {
		GinkgoHelper()
		if s.reopen {
			reopen(ctx)
		}
		start := s.start
		if start == 0 {
			start = slices.Concat(s.writes...)[0]
		}
		w := writer(ctx, cesium.WriterConfig{
			Start:    start,
			Bounded:  s.bounded,
			Unstored: s.unstored,
		})
		for _, stamps := range s.writes {
			if stamps == nil {
				Expect(w.EndDomain(ctx, nil)).To(BeFalse())
				continue
			}
			if s.unstored {
				MustSucceed2(w.Write(ctx, frame(stamps...), nil))
				continue
			}
			write(ctx, w, stamps...)
		}
		// EndDomain commits, so a session that ends its stretch last needs no Commit.
		if s.writes[len(s.writes)-1] != nil {
			MustSucceed2(w.Commit(ctx, nil))
		}
		if s.uncommitted != nil {
			MustSucceed2(w.Write(ctx, frame(s.uncommitted...), nil))
		}
		Expect(w.Close(ctx)).To(Succeed())
	}
	session := func(ctx context.Context, stamps ...telem.TimeStamp) {
		GinkgoHelper()
		play(ctx, clockSession{writes: stampLists{stamps}})
	}
	// bounded opens a writer of the keys that claims only what it commits, at start.
	bounded := func(ctx context.Context, start telem.TimeStamp) *cesium.Writer {
		GinkgoHelper()
		return writer(ctx, cesium.WriterConfig{Start: start, Bounded: true})
	}
	// expectStretches expects the DB to hold the stamps of want and no other, each at
	// its place in its stretch, with a number of its own for each stretch, and the
	// alignments that Write returned.
	expectStretches := func(ctx context.Context, want ...[]telem.TimeStamp) {
		GinkgoHelper()
		of := storedAlignments(ctx)
		expected := make(map[telem.TimeStamp]telem.Alignment)
		numbers := make(set.Set[uint32])
		for _, stamps := range want {
			number := of[stamps[0]].DomainIndex()
			numbers.Add(number)
			for i, stamp := range stamps {
				expected[stamp] = telem.NewAlignment(number, uint32(i))
			}
		}
		Expect(of).To(Equal(expected))
		for _, k := range keys {
			Expect(storedStamps(ctx, k)).
				To(Equal(slices.Sorted(maps.Keys(expected))), "samples of %s", types[k])
		}
		Expect(numbers).To(HaveLen(len(want)), "a number for each stretch")
		Expect(returned).To(Equal(of), "the alignments that Write returned")
	}
	// expectNew expects the stamp at to start a stretch with a new number after the
	// stretch of the stamp before.
	expectNew := func(of map[telem.TimeStamp]telem.Alignment, before, at telem.TimeStamp) {
		GinkgoHelper()
		Expect(of[at].SampleIndex()).To(BeZero())
		Expect(of[at].DomainIndex()).ToNot(Equal(of[before].DomainIndex()))
	}

	DescribeTable("Should go on with the stretch of the clock only in a session that "+
		"starts less than 1.5 of its smallest steps after its last stamp",
		func(ctx SpecContext, sessions, want stampLists) {
			for _, stamps := range sessions {
				session(ctx, stamps...)
			}
			expectStretches(ctx, want...)
			if len(want) == 1 {
				fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, keys...))
				Expect(fr.RawSeries()).To(HaveLen(len(keys)), "one series a channel")
			}
		},
		Entry("half a step after",
			stampLists{{100, 110, 120}, {125, 126}},
			stampLists{{100, 110, 120, 125, 126}}),
		Entry("just less than 1.5 steps after",
			stampLists{{100, 110, 120}, {134, 144}},
			stampLists{{100, 110, 120, 134, 144}}),
		Entry("1.5 steps after",
			stampLists{{100, 110, 120}, {135, 145}},
			stampLists{{100, 110, 120}, {135, 145}}),
		Entry("a short step after a long last step",
			stampLists{{10, 20, 30, 100}, {110}},
			stampLists{{10, 20, 30, 100, 110}}),
		Entry("a long last step after",
			stampLists{{10, 20, 30, 100}, {170}},
			stampLists{{10, 20, 30, 100}, {170}}),
		Entry("a long step after a short last step",
			stampLists{{20, 40, 60, 90, 100}, {120}},
			stampLists{{20, 40, 60, 90, 100}, {120}}),
		Entry("the smallest step after, from the middle of the session",
			stampLists{{100, 120, 130, 150}, {160}},
			stampLists{{100, 120, 130, 150, 160}}),
		Entry("the last step after, with a smaller one in the middle",
			stampLists{{100, 120, 130, 150}, {170}},
			stampLists{{100, 120, 130, 150}, {170}}),
		Entry("over many sessions with ten percent jitter",
			stampLists{{100, 110, 119, 130}, {140, 150}, {160}, {170}},
			stampLists{{100, 110, 119, 130, 140, 150, 160, 170}}),
		Entry("over many sessions after a step of 1 ns",
			stampLists{{100, 110, 111, 130}, {140, 150}, {160}, {170}},
			stampLists{{100, 110, 111, 130}, {140, 150, 160, 170}}),
		Entry("with the gap that a session goes on over as a step",
			stampLists{{100, 120}, {130}, {150}},
			stampLists{{100, 120, 130}, {150}}),
		Entry("with no step from before a gap that breaks the stretch",
			stampLists{{100, 110}, {200, 300}, {400}},
			stampLists{{100, 110}, {200, 300, 400}}),
		Entry("with no step at the first one-stamp session after a break",
			stampLists{{100, 110, 120}, {1000}, {1100}, {1200}, {1300}},
			stampLists{{100, 110, 120}, {1000}, {1100, 1200, 1300}}),
		Entry("in a loop of one-stamp sessions",
			stampLists{{10}, {20}, {30}, {40}, {50}, {60}},
			stampLists{{10}, {20, 30, 40, 50, 60}}),
		Entry("after a session before the last stamp of the clock",
			stampLists{{1000, 1010}, {100, 110}, {1020, 1030}},
			stampLists{{100, 110}, {1000, 1010}, {1020, 1030}}),
	)

	DescribeTable("Should go on with the stretch of the clock or take a new number by "+
		"how each session writes, starts, and ends",
		func(ctx SpecContext, sessions []clockSession, want stampLists) {
			for _, s := range sessions {
				play(ctx, s)
			}
			expectStretches(ctx, want...)
		},
		Entry("with the smallest step of an earlier write", []clockSession{
			{writes: stampLists{{100, 110}, {130, 150}}},
			{writes: stampLists{{160}}},
		}, stampLists{{100, 110, 130, 150, 160}}),
		Entry("not at the step between two writes, when the second has a smaller one",
			[]clockSession{
				{writes: stampLists{{100, 110}, {130, 131}}},
				{writes: stampLists{{141}}},
			},
			stampLists{{100, 110, 130, 131}, {141}}),
		Entry("not at the last step, when an earlier write has a smaller one",
			[]clockSession{
				{writes: stampLists{{100, 110}, {130, 150}}},
				{writes: stampLists{{170}}},
			}, stampLists{{100, 110, 130, 150}, {170}}),
		Entry("with no step back to a kept stretch that a session starts before",
			[]clockSession{
				{writes: stampLists{{200}}},
				{writes: stampLists{{100, 110}}, bounded: true},
				{writes: stampLists{{120}}, bounded: true},
			}, stampLists{{100, 110, 120}, {200}}),
		Entry("from the first stamp of a writer that starts in the gap before it",
			[]clockSession{
				{writes: stampLists{{100, 110, 120}}},
				{writes: stampLists{{130, 140}}, start: 125},
			}, stampLists{{100, 110, 120, 130, 140}}),
		Entry("not from the start of a writer, when its first stamp comes too late",
			[]clockSession{
				{writes: stampLists{{100, 110, 120}}},
				{writes: stampLists{{135, 136}}, start: 130},
			}, stampLists{{100, 110, 120}, {135, 136}}),
		Entry("not at the first session after a reopen, but at the next one",
			[]clockSession{
				{writes: stampLists{{100, 110, 120}}},
				{writes: stampLists{{130, 140}}, reopen: true},
				{writes: stampLists{{150, 160}}},
			}, stampLists{{100, 110, 120}, {130, 140, 150, 160}}),
		Entry("not at the first sample that the one before did not commit",
			[]clockSession{
				{writes: stampLists{{100, 110, 120}}},
				{writes: stampLists{{130}}, uncommitted: []telem.TimeStamp{140}},
				{writes: stampLists{{140}}},
			}, stampLists{{100, 110, 120, 130}, {140}}),
		Entry("not after the samples that the one before did not commit",
			[]clockSession{
				{
					writes:      stampLists{{100, 110, 120}},
					uncommitted: []telem.TimeStamp{130, 140},
				},
				{writes: stampLists{{150, 160}}},
			}, stampLists{{100, 110, 120}, {150, 160}}),
		Entry("not after a session that ends its stretch last", []clockSession{
			{writes: stampLists{{100, 110, 120}, nil}},
			{writes: stampLists{{130, 140}}},
		}, stampLists{{100, 110, 120}, {130, 140}}),
		Entry("with the stretch and the step of a session after it ends one",
			[]clockSession{
				{writes: stampLists{{100, 110}, nil, {120, 220}}},
				{writes: stampLists{{320}}},
			}, stampLists{{100, 110}, {120, 220, 320}}),
		Entry("with no step across a stretch that a session ends", []clockSession{
			{writes: stampLists{{100, 110, 120}, nil, {1000}}},
			{writes: stampLists{{1880}}},
		}, stampLists{{100, 110, 120}, {1000}, {1880}}),
		Entry("not in a session that ends its stretch before its first write",
			[]clockSession{
				{writes: stampLists{{100, 110}}},
				{writes: stampLists{nil, {120}}},
			}, stampLists{{100, 110}, {120}}),
		Entry("after an unstored writer ends its stretch", []clockSession{
			{writes: stampLists{{100, 110, 120}}},
			{writes: stampLists{{130}, nil}, unstored: true},
			{writes: stampLists{{130}}},
		}, stampLists{{100, 110, 120, 130}}),
	)

	DescribeTable("Should start a new stretch on retry in a new writer",
		func(ctx SpecContext, commit bool) {
			var faults syncFaults
			if !commit {
				fs = syncFaultFS{FS: fs, faults: &faults}
				reopen(ctx)
			}
			session(ctx, 8, 9)
			w := bounded(ctx, 10)
			write(ctx, w, 10, 11)
			failure := MatchError(syscall.ENOSPC)
			if commit {
				failure = SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("reaches the claim of another writer")),
				)
				other := bounded(ctx, 12)
				write(ctx, w, 13)
				Expect(w.Commit(ctx, nil)).Error().To(failure)
				Expect(other.Close(ctx)).To(Succeed())
			} else {
				faults.segmentsFull.Store(true)
				Expect(w.Write(ctx, frame(13), nil)).Error().To(failure)
				faults.segmentsFull.Store(false)
			}
			Expect(w.Write(ctx, frame(10, 11), nil)).Error().To(failure)
			Expect(w.Close(ctx)).To(failure)
			lose(11, 13)
			session(ctx, 10, 14)
			session(ctx, 18)
			expectStretches(ctx, stampLists{{8, 9}, {10, 14, 18}}...)
		},
		Entry("after a failed commit", true),
		Entry("after a failed append", false),
	)

	DescribeTable("Should fill an outage between two sessions of a live writer",
		func(ctx SpecContext, full, committed bool) {
			if full {
				// Three samples fill a file, so the first session seals its segments.
				reopen(ctx, cesium.WithFileSizeCap(24))
			}
			session(ctx, second(9), second(10), second(11))
			next := writer(ctx, cesium.WriterConfig{Start: second(13)})
			write(ctx, next, second(13))
			if committed {
				MustSucceed2(next.Commit(ctx, nil))
			}
			missed := bounded(ctx, second(12))
			commit(ctx, missed, second(12))
			Expect(missed.Close(ctx)).To(Succeed())
			commit(ctx, next, second(14))
			Expect(next.Close(ctx)).To(Succeed())
			expectStretches(ctx, seconds(9, 10, 11), seconds(12), seconds(13, 14))
		},
		Entry("before the next session commits", false, false),
		Entry("after the next session commits", false, true),
		Entry("with a full file of the clock", true, true),
	)

	// openAt opens the DB again with a clock that reads at. A writer with no start
	// opens at that time, and seals a segment whose first sample is too old by then.
	openAt := func(ctx context.Context, at telem.TimeStamp) {
		GinkgoHelper()
		reopen(ctx, cesium.WithClock(timetestutil.NewClock(time.Unix(0, int64(at)))))
	}

	DescribeTable(
		"Should leave the time before a session with no start free for a late writer",
		func(
			ctx SpecContext,
			skipsLate bool,
			late []telem.TimeStamp,
			live ...[]telem.TimeStamp,
		) {
			openAt(ctx, second(100))
			for _, stamps := range live {
				w := writer(ctx, cesium.WriterConfig{SkipsLate: skipsLate})
				commit(ctx, w, stamps...)
				Expect(w.Close(ctx)).To(Succeed())
			}
			// A second segment would start a new stretch on its own.
			Expect(entryNames(fs, strconv.Itoa(int(idx)))).To(HaveLen(1))
			w := bounded(ctx, late[0])
			commit(ctx, w, late...)
			Expect(w.Close(ctx)).To(Succeed())
			of := storedAlignments(ctx)
			for _, stamp := range late {
				Expect(of).To(HaveKey(stamp))
			}
			expectNew(of, live[len(live)-2][0], live[len(live)-1][0])
		},
		Entry("at an uneven pace", false,
			[]telem.TimeStamp{second(50), second(60)},
			[]telem.TimeStamp{second(10), second(40)}, []telem.TimeStamp{second(70)}),
		Entry("at an uneven pace, from writers that skip late samples", true,
			[]telem.TimeStamp{second(50), second(60)},
			[]telem.TimeStamp{second(10), second(40)}, []telem.TimeStamp{second(70)}),
		Entry("at an even pace, with one sample in each session", false,
			[]telem.TimeStamp{second(13)},
			[]telem.TimeStamp{second(10)}, []telem.TimeStamp{second(12)},
			[]telem.TimeStamp{second(14)}),
	)

	It("Should leave the time before a session with no start free when the session "+
		"gets its clock from a writer that closes", func(ctx SpecContext) {
		openAt(ctx, second(100))
		cfg := cesium.WriterConfig{
			Types:      types,
			Channels:   keys,
			Clock:      idx,
			Inheriting: true,
		}
		first := MustSucceed(db.OpenWriter(ctx, cfg))
		next := MustSucceed(db.OpenWriter(ctx, cfg))
		commit(ctx, first, second(10), second(40))
		Expect(first.Close(ctx)).To(Succeed())
		commit(ctx, next, second(70))
		late := bounded(ctx, second(50))
		commit(ctx, late, second(50), second(60))
		Expect(late.Close(ctx)).To(Succeed())
		Expect(next.Close(ctx)).To(Succeed())
		of := storedAlignments(ctx)
		Expect(of).To(HaveLen(5))
		expectNew(of, second(40), second(70))
	})

	DescribeTable(
		"Should store each late sample before the first one of a session with no start",
		func(ctx SpecContext, before int) {
			openAt(ctx, second(100))
			session(ctx, second(10), second(40))
			next := writer(ctx, cesium.WriterConfig{})
			late := []telem.TimeStamp{second(50), second(60), second(65)}
			for i, stamp := range late {
				if i == before {
					write(ctx, next, second(70))
				}
				w := bounded(ctx, stamp)
				commit(ctx, w, stamp)
				Expect(w.Close(ctx)).To(Succeed())
			}
			if before == len(late) {
				write(ctx, next, second(70))
			}
			commit(ctx, next, second(80))
			Expect(next.Close(ctx)).To(Succeed())
			of := storedAlignments(ctx)
			Expect(of).To(HaveLen(7))
			expectNew(of, second(65), second(70))
			Expect(of[second(80)]).To(Equal(of[second(70)].AddSamples(1)))
		},
		Entry("when they all come after it", 0),
		Entry("when one comes before it", 1),
		Entry("when they all come before it", 3),
	)

	It(
		"Should take a new number for a session whose gap since the last stamp holds "+
			"the claim of another writer",
		func(ctx SpecContext) {
			a := bounded(ctx, second(10))
			commit(ctx, a, second(10), second(11), second(12))
			Expect(a.Close(ctx)).To(Succeed())
			between := second(12) + telem.SecondTS/2
			b, c := bounded(ctx, second(13)), bounded(ctx, between)
			commit(ctx, b, second(13))
			commit(ctx, c, between)
			Expect(b.Close(ctx)).To(Succeed())
			Expect(c.Close(ctx)).To(Succeed())
			expectStretches(
				ctx, seconds(10, 11, 12), []telem.TimeStamp{between}, seconds(13),
			)
		},
	)

	It("Should keep the time between two segments of one stretch after a switch "+
		"and a reopen", func(ctx SpecContext) {
		clock := timetestutil.NewClock(
			time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
		)
		reopen(ctx, cesium.WithClock(clock), cesium.WithPartSize(1),
			cesium.WithFileSizeCap(16))
		w := bounded(ctx, second(10))
		commit(ctx, w, second(10), second(11), second(12))
		commit(ctx, w, second(14), second(15), second(16))
		Expect(w.Close(ctx)).To(Succeed())
		// Both commits sealed their segments. One switch writes the part.
		Eventually(func() (bool, error) {
			clock.Advance(25 * time.Hour)
			return fs.Exists("0000000000000002.head")
		}).Should(BeTrue())
		Expect(fs.Exists(partFile)).To(BeTrue())
		reopen(ctx)
		expectStretches(ctx, seconds(10, 11, 12, 14, 15, 16))
		other, err := db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: keys,
			Clock:    idx,
			Start:    second(13),
			Bounded:  true,
		})
		if err == nil {
			Expect(other.Close(ctx)).To(Succeed())
		}
		Expect(err).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("inside its stored data")),
		))
	})

	It("Should refuse a writer that starts in the gap that a session that went on "+
		"stores", func(ctx SpecContext) {
		session(ctx, second(10), second(12), second(14))
		session(ctx, second(16), second(18))
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Types:    types,
			Channels: keys,
			Clock:    idx,
			Start:    second(15),
			Bounded:  true,
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("inside its stored data")),
		))
	})

	It("Should go on with no stretch whose last pointer the session cannot extend, so "+
		"no other writer stores into its gap", func(ctx SpecContext) {
		// Each commit seals the segments it fills, so the next session writes new ones.
		reopen(ctx, cesium.WithFileSizeCap(16))
		session(ctx, second(10), second(11), second(12))
		between := second(12) + telem.SecondTS/2
		w := writer(ctx, cesium.WriterConfig{Start: second(13)})
		commit(ctx, w, second(13))
		b := bounded(ctx, between)
		commit(ctx, b, between)
		Expect(b.Close(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
		expectStretches(
			ctx, seconds(10, 11, 12), []telem.TimeStamp{between}, seconds(13),
		)
	})

	DescribeTable("Should go on with the kept stretch of the writer that stored the "+
		"last stamps, when two writers left open segments that end at different "+
		"pointers",
		func(ctx SpecContext, firstCloses, between bool) {
			a, c := bounded(ctx, second(10)), bounded(ctx, second(20))
			commit(ctx, a, seconds(10, 11, 12)...)
			commit(ctx, c, seconds(20, 21, 22)...)
			if !firstCloses {
				a, c = c, a
			}
			Expect(a.Close(ctx)).To(Succeed())
			Expect(c.Close(ctx)).To(Succeed())
			want := stampLists{seconds(10, 11, 12), seconds(20, 21, 22, 23, 24)}
			if between {
				play(ctx, clockSession{writes: stampLists{seconds(13)}, bounded: true})
				// The session of the third writer takes the kept stretch.
				want = stampLists{
					seconds(10, 11, 12), seconds(13),
					seconds(20, 21, 22), seconds(23, 24),
				}
			}
			session(ctx, seconds(23, 24)...)
			expectStretches(ctx, want...)
			reopen(ctx)
			expectStretches(ctx, want...)
		},
		Entry("when the first writer closes first", true, false),
		Entry("when the later writer closes first", false, false),
		Entry("when the first writer closes first, and a third writer stores a stamp "+
			"between them", true, true),
		Entry("when the later writer closes first, and a third writer stores a stamp "+
			"between them", false, true),
	)

	It("Should take a new number when a file size cap sealed the segment of the "+
		"clock and not the segment of a data channel", func(ctx SpecContext) {
		// Three stamps fill 24 bytes of the clock's segment, and three samples of
		// narrow fill 3 bytes of its segment.
		capped := cesium.WithFileSizeCap(20)
		reopen(ctx, capped)
		keys = []cesium.ChannelKey{idx, narrow}
		session(ctx, seconds(10, 11, 12)...)
		session(ctx, seconds(13, 14)...)
		expectStretches(ctx, seconds(10, 11, 12), seconds(13, 14))
		reopen(ctx, capped)
		expectStretches(ctx, seconds(10, 11, 12), seconds(13, 14))
	})

	// Two stamps fill 16 bytes of the clock's segment, and two samples of wide fill 32
	// bytes of its segment, so the cap seals only the segment of wide.
	DescribeTable("Should go on with the stretch of a clock in its open segment, and "+
		"refuse a writer of a data channel alone that starts between two samples "+
		"where the clock has no stamp",
		func(ctx SpecContext, opts ...cesium.Option) {
			keys = []cesium.ChannelKey{idx, wide}
			reopen(ctx, opts...)
			session(ctx, seconds(10, 20)...)
			session(ctx, seconds(34, 44)...)
			// Once before a reopen, and once after it.
			for range 2 {
				Expect(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{wide},
					Clock:    idx,
					Start:    second(27),
					Bounded:  true,
					Types:    types,
				})).Error().To(SatisfyAll(
					MatchError(state.ErrWriteConflict),
					MatchError(ContainSubstring(
						"channel <%d>: writer starts at 1970-01-01T00:00:27Z, "+
							"inside its stored data",
						wide,
					)),
				))
				expectStretches(ctx, seconds(10, 20, 34, 44))
				reopen(ctx, opts...)
			}
		},
		Entry("when one segment holds both samples"),
		Entry(
			"when a file size cap sealed the segment of the first one",
			cesium.WithFileSizeCap(32),
		),
	)

	DescribeTable("Should store the sample of a data channel alone between two others "+
		"when the clock has its stamp, and a file size cap sealed the segment of the "+
		"first one",
		func(ctx SpecContext, deleted bool) {
			capped := cesium.WithFileSizeCap(32)
			reopen(ctx, capped)
			both, alone := []cesium.ChannelKey{idx, wide}, []cesium.ChannelKey{wide}
			keys = both
			session(ctx, seconds(10, 20)...)
			if deleted {
				session(ctx, seconds(30, 40)...)
				Expect(db.DeleteTimeRange(
					ctx, alone, nil, second(30).SpanRange(telem.Second),
				)).To(Succeed())
			} else {
				keys = []cesium.ChannelKey{idx}
				session(ctx, second(30))
				keys = both
				session(ctx, second(40))
			}
			Expect(storedStamps(ctx, wide)).To(Equal(seconds(10, 20, 40)))
			of := storedAlignments(ctx)
			keys = alone
			w := bounded(ctx, second(30))
			MustSucceed2(w.Write(ctx, frame(second(30)), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			keys = both
			Expect(storedStamps(ctx, wide)).To(Equal(seconds(10, 20, 30, 40)))
			Expect(storedAlignments(ctx)).To(Equal(of))
			reopen(ctx, capped)
			Expect(storedStamps(ctx, wide)).To(Equal(seconds(10, 20, 30, 40)))
			Expect(storedAlignments(ctx)).To(Equal(of))
		},
		Entry("after a delete of it", true),
		Entry("after a session of the clock alone", false),
	)

	DescribeTable("Should report the first commit of a session that goes on with the "+
		"kept stretch from the stamp after the last stamp of the stretch",
		func(ctx SpecContext, first int) {
			session(ctx, seconds(1000, 1001)...)
			session(ctx, seconds(100, 110, 120)...)
			var changes []cesium.HistoryChange
			DeferCleanup(db.OnHistoryChange(
				func(_ context.Context, c cesium.HistoryChange) {
					changes = append(changes, c)
				},
			))
			next := seconds(first, first+1)
			session(ctx, next...)
			expectStretches(
				ctx, append(seconds(100, 110, 120), next...), seconds(1000, 1001),
			)
			tr := (second(120) + 1).Range(next[1] + 1)
			Expect(changes).To(ConsistOf(
				cesium.HistoryChange{
					Key:       idx,
					TimeRange: tr,
					Kind:      cesium.HistoryAdded,
				},
				cesium.HistoryChange{
					Key:       data,
					TimeRange: tr,
					Kind:      cesium.HistoryAdded,
				},
				cesium.HistoryChange{
					Key:       text,
					TimeRange: tr,
					Kind:      cesium.HistoryAdded,
				},
			))
		},
		Entry("one step after", 130),
		Entry("less than 1.5 steps after", 134),
	)

	DescribeTable("Should take a new number in the session after one that fails a sync",
		func(ctx SpecContext, clean stampLists, failed []telem.TimeStamp, syncs bool) {
			failing := &atomic.Bool{}
			fs = failWhile(fs, segmentSync, failing, syscall.EIO)
			reopen(ctx)
			for _, stamps := range clean {
				session(ctx, stamps...)
			}
			w := writer(ctx, cesium.WriterConfig{Start: failed[0]})
			commit(ctx, w, failed...)
			lost := returned[failed[0]].DomainIndex()
			lose(failed...)
			failing.Store(true)
			if syncs {
				Expect(w.Sync(ctx)).To(MatchError(syscall.EIO))
				failing.Store(false)
			}
			Expect(w.Close(ctx)).To(MatchError(syscall.EIO))
			failing.Store(false)
			session(ctx, seconds(11, 12)...)
			Expect(returned[second(11)].DomainIndex()).ToNot(Equal(lost))
			expectStretches(ctx, append(clean, seconds(11, 12))...)
		},
		Entry("at its close", nil, seconds(8, 9, 10), false),
		Entry("at its close, though the session before that closed clean",
			stampLists{seconds(8, 9, 10)}, seconds(50, 51, 52), false),
		Entry("at a Sync before its close", nil, seconds(8, 9, 10), true),
	)

	DescribeTable(
		"Should take no step from the only stamp of a session that stored none",
		func(
			ctx SpecContext,
			end func(context.Context, *cesium.Writer, *atomic.Bool),
		) {
			failing := &atomic.Bool{}
			fs = failWhile(fs, func(c *fstestutil.Call) bool {
				return segmentSync(c) ||
					(c.Op == fstestutil.OpWriteAt && path.Ext(c.Path) == ".seg")
			}, failing, syscall.EIO)
			reopen(ctx)
			w := writer(ctx, cesium.WriterConfig{Start: second(10)})
			MustSucceed2(w.Write(ctx, frame(second(10)), nil))
			end(ctx, w, failing)
			failing.Store(false)
			session(ctx, second(20))
			// Less than 1.5 steps after, if the lost stamp gave a step.
			session(ctx, second(34))
			expectStretches(ctx, seconds(20), seconds(34))
		},
		Entry("with no commit", func(
			ctx context.Context, w *cesium.Writer, _ *atomic.Bool,
		) {
			GinkgoHelper()
			Expect(w.Close(ctx)).To(Succeed())
		}),
		Entry("with a failed sync at its close", func(
			ctx context.Context, w *cesium.Writer, failing *atomic.Bool,
		) {
			GinkgoHelper()
			MustSucceed2(w.Commit(ctx, nil))
			failing.Store(true)
			Expect(w.Close(ctx)).To(MatchError(syscall.EIO))
		}),
		Entry("with a failed Sync", func(
			ctx context.Context, w *cesium.Writer, failing *atomic.Bool,
		) {
			GinkgoHelper()
			MustSucceed2(w.Commit(ctx, nil))
			failing.Store(true)
			Expect(w.Sync(ctx)).To(MatchError(syscall.EIO))
			failing.Store(false)
			Expect(w.Close(ctx)).To(MatchError(syscall.EIO))
		}),
		Entry("with a failed write after it", func(
			ctx context.Context, w *cesium.Writer, failing *atomic.Bool,
		) {
			GinkgoHelper()
			failing.Store(true)
			Expect(w.Write(ctx, frame(second(11)), nil)).Error().
				To(MatchError(syscall.EIO))
			failing.Store(false)
			Expect(w.Close(ctx)).To(MatchError(syscall.EIO))
		}),
	)

	It("Should take a stored number in the session after an unstored one", func(
		ctx SpecContext,
	) {
		w := writer(ctx, cesium.WriterConfig{Start: second(9), Unstored: true})
		fr, _ := MustSucceed2(w.Write(ctx, frame(seconds(9, 10)...), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
		streamed := alignmentsOf(fr)
		Expect(streamed[second(9)].DomainIndex()).
			To(BeNumerically(">=", telem.LeadingDomain))
		session(ctx, seconds(11, 12)...)
		expectStretches(ctx, seconds(11, 12))
		Expect(returned[second(11)].DomainIndex()).
			To(BeNumerically("<", telem.LeadingDomain))
	})

	It("Should take no number at a segment roll inside a stretch", func(
		ctx SpecContext,
	) {
		reopen(ctx, cesium.WithFileSizeCap(telem.Megabyte))
		width = 200_000
		// The first session passes the cap, so the second starts a new text segment.
		session(ctx, seconds(1, 2, 3, 4, 5, 6)...)
		session(ctx, seconds(7, 8)...)
		Expect(segments(fs, text)).To(HaveLen(2))
		expectStretches(ctx, seconds(1, 2, 3, 4, 5, 6, 7, 8))
	})

	It("Should keep the stretch of each clock while sessions on other clocks run at "+
		"once", func(ctx SpecContext) {
		const clocks = 8
		live := make([][]telem.Alignment, clocks)
		var wg sync.WaitGroup
		for c := range live {
			clock := GenerateChannelKey()
			value := GenerateChannelKey()
			wg.Go(func() {
				defer GinkgoRecover()
				for s := range telem.TimeStamp(6) {
					at := second(s + 1)
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Start:    at,
						Channels: []cesium.ChannelKey{clock, value},
						Clock:    clock,
						Types: testutil.Types(
							withIndex(clock, value, telem.Uint8T)...,
						),
					}))
					fr, _ := MustSucceed2(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{clock, value},
						[]telem.Series{
							telem.NewSeriesV(at),
							telem.NewSeriesV[uint8](1),
						},
					), nil))
					MustSucceed2(w.Commit(ctx, nil))
					Expect(w.Close(ctx)).To(Succeed())
					live[c] = append(live[c], fr.Get(clock).Series[0].Alignment)
				}
			})
		}
		wg.Wait()
		numbers := make(set.Set[uint32])
		for _, of := range live {
			first, next := of[0].DomainIndex(), of[1].DomainIndex()
			want := make([]telem.Alignment, 6)
			want[0] = telem.NewAlignment(first, 0)
			for i := range uint32(5) {
				want[i+1] = telem.NewAlignment(next, i)
			}
			Expect(of).To(Equal(want))
			numbers.Add(first, next)
		}
		Expect(numbers).To(HaveLen(2 * clocks))
	})

	It("Should continue the stretch of each clean session of the crash workload",
		func(ctx SpecContext) {
			inner := MustSucceed(newTakeoverEngine(ctx, xfs.NewMem(), crash.Durable))
			DeferCleanup(inner.Close)
			e := &stretchEngine{takeoverEngine: inner}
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
