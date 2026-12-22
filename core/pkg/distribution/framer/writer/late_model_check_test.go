// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"context"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// lateModel holds what an Arc's writer and other writers of one clock sent, and what
// the stream and the responses said about it. The value of a sample is its stamp in
// seconds times 1000 plus the number of its write, so it names its stamp.
type lateModel struct {
	db      *testDB
	clock   channel.Key
	data    channel.Keys
	streams map[channel.Key]map[int64]int
	// kept holds the old commands of the Arc, which are stored and not streamed, and
	// clicks the time of the newest streamed command of another writer.
	kept   map[channel.Key]map[int64]bool
	clicks map[channel.Key]int64
	gone   map[int64]bool
	stored map[int64]bool
	log    []string
	// sessions holds the first and last stamp that each session of another writer
	// wrote.
	sessions [][2]int64
	last     int64
	front    int64
	write    int64
	// moves is true when control can move during a write, so a frame can hold fewer
	// samples of a data channel than of the clock.
	moves bool
}

// between reports whether stamp is between two samples of one session of another
// writer,
// where the storage has no room for it.
func (m *lateModel) between(stamp int64) bool {
	return slices.ContainsFunc(m.sessions, func(s [2]int64) bool {
		return s[0] <= stamp && stamp <= s[1]
	})
}

func (m *lateModel) note(format string, args ...any) {
	m.log = append(m.log, fmt.Sprintf(format, args...))
}

func (m *lateModel) story() string {
	story := "\n"
	for _, line := range m.log {
		story += line + "\n"
	}
	return story
}

func (m *lateModel) frame(keys channel.Keys, stamps []int64) frame.Frame {
	m.write++
	clock := make([]telem.TimeStamp, len(stamps))
	values := make([]int64, len(stamps))
	for i, stamp := range stamps {
		clock[i] = telem.TimeStamp(stamp) * telem.SecondTS
		values[i] = stamp*1000 + m.write%1000
	}
	series := make([]telem.Series, len(keys))
	for i, key := range keys {
		if key == m.clock {
			series[i] = telem.NewSeriesV(clock...)
		} else {
			series[i] = telem.NewSeriesV(slices.Clone(values)...)
		}
	}
	return frame.NewMulti(keys, series)
}

// drain reads the frames that the last write sent live, and returns the stamps in
// seconds that it sent for each data channel.
func (m *lateModel) drain() map[channel.Key][]int64 {
	GinkgoHelper()
	sent := make(map[channel.Key][]int64)
	for {
		select {
		case rel := <-m.db.writes.Outlet():
			var stamps []int64
			for _, series := range rel.Frame.Get(m.clock).Series {
				for _, stamp := range series.Unmarshal[telem.TimeStamp]() {
					stamps = append(stamps, int64(stamp/telem.SecondTS))
				}
			}
			for _, key := range m.data {
				var at []int64
				for _, series := range rel.Frame.Get(key).Series {
					for _, value := range series.Unmarshal[int64]() {
						at = append(at, value/1000)
						m.streams[key][value]++
						Expect(m.streams[key][value]).To(Equal(1), m.story())
					}
				}
				if !m.moves && len(at) > 0 {
					// A stamp stays while the other channel sends its sample.
					Expect(stamps[max(0, len(stamps)-len(at)):]).
						To(Equal(at), m.story())
				}
				sent[key] = append(sent[key], at...)
			}
		default:
			return sent
		}
	}
}

func (m *lateModel) accept(sent map[channel.Key][]int64) {
	for _, stamps := range sent {
		for _, stamp := range stamps {
			m.stored[stamp] = true
			m.front = max(m.front, stamp)
		}
	}
}

// expectStored expects db to hold each live sample that no delete took, once and at its
// own time, and nothing else.
func (m *lateModel) expectStored(ctx context.Context, db *testDB, when string) {
	GinkgoHelper()
	for i, key := range m.data {
		var want, got []int64
		for value := range m.streams[key] {
			if !m.gone[value] {
				want = append(want, value)
			}
		}
		for value := range m.kept[key] {
			if !m.gone[value] {
				want = append(want, value)
			}
		}
		slices.Sort(want)
		k := cesium.ChannelKey(key)
		for _, series := range MustSucceed(
			db.Read(ctx, telem.TimeRangeMax, k),
		).Get(k).Series {
			got = append(got, series.Unmarshal[int64]()...)
		}
		Expect(got).To(Equal(want), "%s, channel %d%s", when, i, m.story())
		for _, value := range want {
			at := telem.TimeStamp(value/1000) * telem.SecondTS
			var one []int64
			for _, series := range MustSucceed(
				db.Read(ctx, at.SpanRange(1), k),
			).Get(k).Series {
				one = append(one, series.Unmarshal[int64]()...)
			}
			Expect(one).To(
				Equal([]int64{value}),
				"%s, channel %d at %d s%s", when, i, value/1000, m.story(),
			)
		}
	}
}

// otherWrites is the number of the first write of the other writers in a lateMoveCase.
const otherWrites = 500

// expectMoved checks that db holds each sample that the stream sent, and that each
// other stored sample of a channel is more than a second older than a sample of
// another writer that the stream sent.
func (m *lateModel) expectMoved(ctx context.Context, db *testDB) {
	GinkgoHelper()
	for i, key := range m.data {
		k := cesium.ChannelKey(key)
		got := map[int64]bool{}
		for _, series := range MustSucceed(
			db.Read(ctx, telem.TimeRangeMax, k),
		).Get(k).Series {
			for _, value := range series.Unmarshal[int64]() {
				got[value] = true
			}
		}
		var newest int64
		for value := range m.streams[key] {
			Expect(got[value]).To(BeTrue(), "channel %d lost %d%s", i, value, m.story())
			if value%1000 >= otherWrites {
				newest = max(newest, value/1000)
			}
		}
		for value := range got {
			if m.streams[key][value] == 0 {
				Expect(value/1000).To(
					BeNumerically("<", newest-1),
					"channel %d kept %d from the stream%s", i, value, m.story(),
				)
			}
		}
	}
}

var _ = Describe("Late samples against a model", func() {
	DescribeTable("Should store what it streams, name the rest as late, and go on",
		func(ctx SpecContext, from uint64, deletes bool) {
			for key := from; key < from+60; key++ {
				lateModelCase(ctx, key, deletes)
			}
		},
		Entry("with no delete, first keys", uint64(0), false),
		Entry("with no delete, more keys", uint64(1000), false),
		Entry("with deletes, first keys", uint64(2000), true),
		Entry("with deletes, more keys", uint64(3000), true),
	)

	DescribeTable("Should store what it streams, and stream all but old samples, while control moves",
		func(ctx SpecContext, from uint64) {
			for key := from; key < from+15; key++ {
				lateMoveCase(ctx, key)
			}
		},
		Entry("first keys", uint64(4000)),
		Entry("more keys", uint64(5000)),
	)

	It("Should cut only old samples from a frame that lost control halfway", func(
		ctx SpecContext,
	) {
		for key := uint64(6000); key < 6400; key++ {
			lateMoveCase(ctx, key)
		}
	})
})

// lateMoveCase writes frames with late samples from the writer of an Arc while other
// writers take and give back one or two of its channels.
func lateMoveCase(ctx SpecContext, runKey uint64) {
	GinkgoHelper()
	rng := rand.New(rand.NewPCG(runKey, 8219))
	db := openTestDB(ctx, MustSucceed(fault.New(fault.Config{})))
	m := newLateModel(ctx, db, runKey)
	m.moves = true
	keys := channel.Keys{m.clock, m.data[0], m.data[1]}
	arc := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
		ControlSubject: testSubject,
		Keys:           keys,
		Authorities:    []control.Authority{100},
		SkipsLate:      new(true),
	}))
	var front atomic.Int64
	front.Store(10)
	frames := make([][]int64, 150)
	for i := range frames {
		frames[i] = make([]int64, 8)
		for j := range frames[i] {
			frames[i][j] = int64(rng.IntN(6)) - 1
		}
	}
	done := make(chan struct{})
	go func() {
		defer GinkgoRecover()
		defer close(done)
		for _, steps := range frames {
			at := front.Load() - 2
			stamps := make([]int64, len(steps))
			for i, step := range steps {
				at += step
				stamps[i] = at
			}
			front.Store(max(front.Load(), slices.Max(stamps)))
			Expect(arc.Write(m.frame(keys, stamps))).Error().ToNot(HaveOccurred())
		}
	}()
	other := &lateModel{clock: m.clock, write: otherWrites}
	for i := 0; ; i++ {
		select {
		case <-done:
			Expect(arc.Close()).To(Succeed())
			m.drain()
			m.expectMoved(ctx, db)
			return
		default:
		}
		otherKeys := [...]channel.Keys{
			keys, {m.clock, m.data[0]}, {m.data[1]},
		}[rng.IntN(3)]
		name := fmt.Sprintf("other %d", i)
		start := front.Load() + 3
		w, err := db.svc.Open(context.WithoutCancel(ctx), writer.Config{
			ControlSubject: control.Subject{Key: name, Name: name},
			Keys:           otherKeys,
			Start:          telem.TimeStamp(start) * telem.SecondTS,
			Authorities:    []control.Authority{200},
			SkipsLate:      new(true),
		})
		if err != nil {
			// The Arc stored a sample at start in the meantime.
			Expect(err).To(MatchError(validate.ErrValidation))
			continue
		}
		if len(otherKeys) > 1 {
			Expect(w.Write(other.frame(otherKeys, []int64{start, start + 1}))).
				Error().ToNot(HaveOccurred())
		}
		Expect(w.Close()).To(Succeed())
	}
}

// newLateModel returns the model of a new clock of db with two data channels.
func newLateModel(ctx context.Context, db *testDB, runKey uint64) *lateModel {
	GinkgoHelper()
	m := &lateModel{
		db:      db,
		clock:   channel.Key(GenerateChannelKey()),
		streams: map[channel.Key]map[int64]int{},
		kept:    map[channel.Key]map[int64]bool{},
		clicks:  map[channel.Key]int64{},
		gone:    map[int64]bool{},
		stored:  map[int64]bool{},
		front:   10,
	}
	m.note("key %d", runKey)
	Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
		Key: cesium.ChannelKey(m.clock), IsIndex: true, DataType: telem.TimestampT,
	})).To(Succeed())
	for range 2 {
		key := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
			Key: key, Index: cesium.ChannelKey(m.clock), DataType: telem.Int64T,
		})).To(Succeed())
		m.data = append(m.data, channel.Key(key))
		m.streams[channel.Key(key)] = map[int64]int{}
		m.kept[channel.Key(key)] = map[int64]bool{}
	}
	return m
}

func lateModelCase(ctx SpecContext, runKey uint64, deletes bool) {
	GinkgoHelper()
	rng := rand.New(rand.NewPCG(runKey, 8219))
	fsys := MustSucceed(fault.New(fault.Config{}))
	db := openTestDB(ctx, fsys)
	m := newLateModel(ctx, db, runKey)
	keys := channel.Keys{m.clock, m.data[0], m.data[1]}
	arc := MustSucceed(db.svc.NewStream(ctx, writer.Config{
		ControlSubject:           testSubject,
		Keys:                     keys,
		Authorities:              []control.Authority{100},
		Sync:                     new(true),
		SkipsLate:                new(true),
		AutoIndexPersistInterval: writer.AlwaysIndexPersistOnAutoCommit,
	}))
	sCtx, cancel := signal.Isolated()
	defer cancel()
	in, out := confluencetestutil.Attach(arc, 1)
	arc.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	var (
		other     *writer.Writer
		otherKeys channel.Keys
		otherLast int64
		others    int
	)
	closeOther := func() {
		GinkgoHelper()
		if other == nil {
			return
		}
		m.note("other closes")
		Expect(other.Close()).To(Succeed(), m.story())
		m.accept(m.drain())
		other = nil
	}
	for range 14 {
		switch pick := rng.IntN(10); {
		case pick < 6:
			n := 1 + rng.IntN(5)
			stamps := make([]int64, n)
			at := max(1, m.front-int64(rng.IntN(5)))
			for i := range stamps {
				at = max(1, at+int64(rng.IntN(5))-1)
				stamps[i] = at
			}
			fr := m.frame(keys, stamps)
			in.Inlet() <- writer.Request{Command: writer.CommandWrite, Frame: fr}
			var res writer.Response
			Eventually(ctx, out.Outlet()).Should(Receive(&res), m.story())
			m.note("arc writes %v: authorized %t, late %v",
				stamps, res.Authorized, res.Late)
			Expect(res.Err).To(Succeed(), m.story())
			sent := m.drain()
			m.note("  sent %v and %v", sent[m.data[0]], sent[m.data[1]])
			for i, key := range m.data {
				if other != nil && slices.Contains(otherKeys, key) {
					Expect(sent[key]).To(BeEmpty(), m.story())
					continue
				}
				if other != nil && slices.Contains(otherKeys, m.clock) {
					continue
				}
				var leftOut, old int
				for _, l := range res.Late {
					if slices.Contains(l.Keys, key) {
						if l.Outcome == writer.LateOutcomeOld {
							old += int(l.Samples)
						} else {
							leftOut += int(l.Samples)
						}
					}
				}
				var landed, streamed []int64
				k := cesium.ChannelKey(key)
				for _, series := range MustSucceed(
					db.Read(ctx, telem.TimeRangeMax, k),
				).Get(k).Series {
					for _, value := range series.Unmarshal[int64]() {
						if value%1000 != m.write%1000 {
							continue
						}
						landed = append(landed, value/1000)
						if click := m.clicks[key]; value/1000 < click-1 {
							m.kept[key][value] = true
						} else {
							streamed = append(streamed, value/1000)
						}
					}
				}
				m.note(
					"  channel %d stored %v, last click %d",
					i,
					landed,
					m.clicks[key],
				)
				Expect(sent[key]).To(Equal(streamed), "channel %d%s", i, m.story())
				Expect(old).To(Equal(len(landed)-len(streamed)), "channel %d%s", i,
					m.story())
				Expect(leftOut).To(Equal(n-len(landed)), "channel %d%s", i, m.story())
				for _, stamp := range landed {
					m.stored[stamp] = true
					m.last = max(m.last, stamp)
				}
			}
			m.accept(sent)
			for _, stamps := range sent {
				for _, stamp := range stamps {
					m.last = max(m.last, stamp)
				}
			}
		case pick < 8 && other == nil:
			others++
			start := m.front + 1 + int64(rng.IntN(4))
			otherKeys = [...]channel.Keys{
				keys, {m.clock, m.data[0]}, {m.data[1]},
			}[rng.IntN(3)]
			name := fmt.Sprintf("other %d", others)
			skips := rng.IntN(2) == 0
			m.note("%s opens on %d channels from %d, skips late %t",
				name, len(otherKeys), start, skips)
			other = MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
				ControlSubject:           control.Subject{Key: name, Name: name},
				Keys:                     otherKeys,
				Start:                    telem.TimeStamp(start) * telem.SecondTS,
				Authorities:              []control.Authority{200},
				Sync:                     new(true),
				SkipsLate:                &skips,
				AutoIndexPersistInterval: writer.AlwaysIndexPersistOnAutoCommit,
			}))
			otherLast = start - 1
			m.sessions = append(m.sessions, [2]int64{math.MaxInt64, 0})
		case pick < 8 && slices.Contains(otherKeys, m.clock):
			stamps := make([]int64, 1+rng.IntN(3))
			for i := range stamps {
				otherLast = max(otherLast, m.front) + 1 + int64(rng.IntN(3))
				m.front = otherLast
				stamps[i] = otherLast
			}
			m.note("other writes %v", stamps)
			session := &m.sessions[len(m.sessions)-1]
			session[0] = min(session[0], stamps[0])
			session[1] = otherLast
			Expect(other.Write(m.frame(otherKeys, stamps))).To(BeTrue(), m.story())
			sent := m.drain()
			for key, stamps := range sent {
				if len(stamps) > 0 {
					m.clicks[key] = max(m.clicks[key], slices.Max(stamps))
				}
			}
			m.accept(sent)
		case pick == 8:
			closeOther()
		case pick == 9 && deletes:
			from := max(1, m.front-int64(rng.IntN(8)))
			to := from + 1 + int64(rng.IntN(4))
			m.note("delete from %d to %d", from, to)
			tr := telem.TimeRange{
				Start: telem.TimeStamp(from) * telem.SecondTS,
				End:   telem.TimeStamp(to) * telem.SecondTS,
			}
			ks := make([]cesium.ChannelKey, len(keys))
			for i, key := range keys {
				ks[i] = cesium.ChannelKey(key)
			}
			if err := db.DeleteTimeRange(ctx, ks, nil, tr); err != nil {
				m.note("  refused: %v", err)
				continue
			}
			for _, key := range m.data {
				for _, value := range slices.Collect(maps.Keys(m.streams[key])) {
					if value/1000 >= from && value/1000 < to {
						m.gone[value] = true
						delete(m.stored, value/1000)
					}
				}
				for value := range m.kept[key] {
					if value/1000 >= from && value/1000 < to {
						m.gone[value] = true
						delete(m.stored, value/1000)
					}
				}
			}
		}
	}
	image := MustSucceed(fsys.Crash(fault.CrashConfig{}))
	closeOther()
	in.Close()
	Eventually(ctx, out.Outlet()).Should(BeClosed(), m.story())
	Expect(sCtx.Wait()).To(Succeed(), m.story())
	m.accept(m.drain())
	m.expectStored(ctx, db, "after the close")
	m.expectStored(ctx, mustOpenLogDBOnFS(ctx, image), "after a crash")
}
