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
	"math/rand/v2"
	"slices"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// sampleState is the state of one data channel at one stamp of the clock.
type sampleState uint8

const (
	// sampleFree has no sample.
	sampleFree sampleState = iota
	// sampleWaiting has a sample that no commit of its writer stored yet.
	sampleWaiting
	// sampleStored has a stored sample.
	sampleStored
)

// gapFiller is a bounded writer of the data channel at key in a waitingModel, for the
// samples from position at to position end.
type gapFiller struct {
	w            *cesium.Writer
	key, at, end int
}

// sayf prints a step of a model when its spec fails.
func sayf(format string, args ...any) { GinkgoWriter.Printf(format+"\n", args...) }

// heldBack returns which of two data channels a commit holds back: one of them six
// times of eight, so that they often wait in turns, or both, or none.
func heldBack(rng *rand.Rand) [2]bool {
	n := rng.IntN(8)
	return [2]bool{n < 3 || n == 6, 3 <= n && n < 7}
}

// waitingModel writes an int64 and a string channel with one writer against a clock
// with many closed stretches, while bounded writers fill the gaps that it leaves. A
// commit can hold one or both channels back, and a write can leave a channel out. Each
// sample holds the second of its stamp.
type waitingModel struct {
	rng  *rand.Rand
	db   *cesium.DB
	idx  cesium.ChannelKey
	keys [2]cesium.ChannelKey
	// seconds holds the second of each stamp of the clock, and stretch the position of
	// the first stamp of the same stretch.
	seconds, stretch []int
	samples          [2][]sampleState
	w                *cesium.Writer
	// next is the position of the next sample of w, and limit that of the first stored
	// sample after its start, which w must not reach.
	next, limit int
	// from is the position of the start of w, or of the start of the last stretch that
	// a commit of w entered.
	from int
	// claimed holds from for each data channel as it was after the last commit that
	// left none of its samples waiting. w claims no time of the channel before it.
	claimed [2]int
	gap     *gapFiller
}

func (m *waitingModel) series(key, at, end int) telem.Series {
	if key == 0 {
		values := make([]int64, 0, end-at)
		for _, s := range m.seconds[at:end] {
			values = append(values, int64(s))
		}
		return telem.NewSeries(values)
	}
	values := make([]string, 0, end-at)
	for _, s := range m.seconds[at:end] {
		values = append(values, strconv.Itoa(s))
	}
	return telem.NewSeriesV(values...)
}

func (m *waitingModel) config(at int, keys ...cesium.ChannelKey) cesium.WriterConfig {
	return cesium.WriterConfig{
		Clock:    m.idx,
		Channels: keys,
		Start:    telem.TimeStamp(m.seconds[at]) * telem.SecondTS,
		Types: testutil.Types(
			testutil.Channel{Key: m.idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: m.keys[0], Index: m.idx, DataType: telem.Int64T},
			testutil.Channel{Key: m.keys[1], Index: m.idx, DataType: telem.StringT},
		),
	}
}

// open opens the writer at a stamp where no data channel has a sample. It returns false
// when no such stamp is left.
func (m *waitingModel) open(ctx context.Context) bool {
	GinkgoHelper()
	taken := func(at int) bool {
		return m.samples[0][at] != sampleFree || m.samples[1][at] != sampleFree
	}
	var starts []int
	for at := range m.seconds {
		if !taken(at) {
			starts = append(starts, at)
		}
	}
	if len(starts) == 0 {
		return false
	}
	m.next = starts[m.rng.IntN(len(starts))]
	m.from = m.next
	m.claimed = [2]int{m.from, m.from}
	m.limit = m.next + 1
	for m.limit < len(m.seconds) && !taken(m.limit) {
		m.limit++
	}
	m.w = MustSucceed(m.db.OpenWriter(ctx, m.config(m.next, m.keys[:]...)))
	sayf("opens at %d", m.seconds[m.next])
	return true
}

// write writes samples of both channels, or leaves one of them out.
func (m *waitingModel) write(ctx context.Context) {
	GinkgoHelper()
	end := min(m.next+1+m.rng.IntN(4), m.limit)
	if end == m.next {
		return
	}
	out := m.rng.IntN(4)
	MustSucceed2(m.w.Write(
		ctx,
		telem.MultiFrame(m.keys[:], []telem.Series{
			m.series(0, m.next, end), m.series(1, m.next, end),
		}),
		func(key cesium.ChannelKey) bool { return out < 2 && key == m.keys[out] },
	))
	sayf("writes %v, leaves out %d", m.seconds[m.next:end], out)
	for key := range m.samples {
		if key == out {
			continue
		}
		for at := m.next; at < end; at++ {
			m.samples[key][at] = sampleWaiting
		}
	}
	m.next = end
}

// commit commits, and can hold data channels back.
func (m *waitingModel) commit(ctx context.Context) {
	GinkgoHelper()
	held := heldBack(m.rng)
	sayf("commits, holds %v", held)
	_, skipped := MustSucceed2(m.w.Commit(ctx, func(key cesium.ChannelKey) bool {
		i := slices.Index(m.keys[:], key)
		return i >= 0 && held[i]
	}))
	var waits [2]bool
	for key, samples := range m.samples {
		waits[key] = held[key] && slices.Contains(samples, sampleWaiting)
		if held[key] {
			continue
		}
		for at, s := range samples {
			if s == sampleWaiting {
				samples[at] = sampleStored
				m.from = max(m.from, m.stretch[at])
			}
		}
	}
	Expect(skipped).To(Equal(waits[0] || waits[1]))
	for key := range waits {
		if !waits[key] {
			m.claimed[key] = m.from
		}
	}
}

// reopen closes the writer, which drops the samples that its last commit held back, and
// opens it at another start.
func (m *waitingModel) reopen(ctx context.Context) {
	GinkgoHelper()
	m.close(ctx)
	if !m.open(ctx) {
		m.w = nil
	}
}

func (m *waitingModel) close(ctx context.Context) {
	GinkgoHelper()
	if m.gap != nil {
		m.fill(ctx)
	}
	m.commit(ctx)
	Expect(m.w.Close(ctx)).To(Succeed())
	sayf("closes")
	for _, samples := range m.samples {
		for at, s := range samples {
			if s == sampleWaiting {
				samples[at] = sampleFree
			}
		}
	}
}

// waitingAndFree gives the places of key that hold a waiting sample and the places of
// key that hold no sample.
func (m *waitingModel) waitingAndFree(key int) (waiting, free []int) {
	GinkgoHelper()
	for at, s := range m.samples[key] {
		switch s {
		case sampleWaiting:
			waiting = append(waiting, at)
		case sampleFree:
			free = append(free, at)
		case sampleStored:
		default:
			Fail("unknown sample state " + strconv.Itoa(int(s)))
		}
	}
	return waiting, free
}

// openGap opens a bounded writer of one data channel at a stamp with no stored sample.
// The time of a waiting sample and of the next samples of the writer must refuse it.
// The time before the claim of the channel must not: the claim starts at the last
// stretch that the writer entered, or stays where it was while a sample waits.
func (m *waitingModel) openGap(ctx context.Context) {
	GinkgoHelper()
	key := m.rng.IntN(2)
	waiting, free := m.waitingAndFree(key)
	places := free
	if len(free) == 0 || (len(waiting) > 0 && m.rng.IntN(2) == 0) {
		places = waiting
	}
	if len(places) == 0 {
		return
	}
	at := places[m.rng.IntN(len(places))]
	// The last free places before the claim show a claim that starts too early.
	if n, _ := slices.BinarySearch(free, m.claimed[key]); n > 0 && m.rng.IntN(2) == 0 {
		at = free[n-1-m.rng.IntN(min(n, 4))]
	}
	cfg := m.config(at, m.keys[key])
	cfg.Bounded = true
	sayf("opens a gap writer of %d at %d", key, m.seconds[at])
	reaches := MatchError(ContainSubstring("reaches the claim"))
	if m.samples[key][at] == sampleWaiting || (m.next <= at && at < m.limit) {
		Expect(m.db.OpenWriter(ctx, cfg)).Error().To(reaches)
		return
	}
	end, claimed := at+1, m.claimed[key]
	if len(waiting) > 0 {
		claimed = min(claimed, m.stretch[waiting[0]])
	}
	if at >= claimed {
		w, err := m.db.OpenWriter(ctx, cfg)
		if err != nil {
			Expect(err).To(reaches)
			return
		}
		m.gap = &gapFiller{w: w, key: key, at: at, end: end}
		return
	}
	most := min(at+1+m.rng.IntN(3), claimed)
	for end < most && m.samples[key][end] == sampleFree {
		end++
	}
	w := MustSucceed(m.db.OpenWriter(ctx, cfg))
	m.gap = &gapFiller{w: w, key: key, at: at, end: end}
}

// fill stores the samples of the open gap writer and closes it.
func (m *waitingModel) fill(ctx context.Context) {
	GinkgoHelper()
	g := m.gap
	m.gap = nil
	sayf("fills %v of %d", m.seconds[g.at:g.end], g.key)
	MustSucceed2(g.w.Write(
		ctx,
		telem.UnaryFrame(m.keys[g.key], m.series(g.key, g.at, g.end)),
		nil,
	))
	MustSucceed2(g.w.Commit(ctx, nil))
	Expect(g.w.Close(ctx)).To(Succeed())
	for at := g.at; at < g.end; at++ {
		m.samples[g.key][at] = sampleStored
	}
}

// check expects db to read each stored sample at its own stamp, and no other one.
func (m *waitingModel) check(ctx context.Context, db *cesium.DB) {
	GinkgoHelper()
	for key, samples := range m.samples {
		read := func(tr telem.TimeRange) []byte {
			GinkgoHelper()
			var got []byte
			for _, s := range MustSucceed(db.Read(ctx, tr, m.keys[key])).
				Get(m.keys[key]).Series {
				got = append(got, s.Data...)
			}
			return got
		}
		var all []byte
		for at, s := range samples {
			var want []byte
			if s == sampleStored {
				want = m.series(key, at, at+1).Data
			}
			all = append(all, want...)
			tr := (telem.TimeStamp(m.seconds[at]) * telem.SecondTS).
				SpanRange(telem.Second)
			Expect(read(tr)).To(Equal(want), "channel %d at %d", key, m.seconds[at])
		}
		Expect(read(telem.TimeRangeMax)).To(Equal(all), "channel %d", key)
	}
}

var _ = Describe("Check: the time of the samples that wait for a commit", func() {
	const sequences = 128
	entries := make([]TableEntry, 0, sequences)
	for sequence := range uint64(sequences) {
		entries = append(
			entries,
			Entry(fmt.Sprintf("sequence %d", sequence), sequence),
		)
	}
	DescribeTable("Should stay with their writer, and leave the time before them free",
		func(ctx SpecContext, sequence uint64) {
			fs := xfs.NewMem()
			open := func() *cesium.DB {
				GinkgoHelper()
				return openDBOnFS(
					ctx,
					fs,
					cesium.WithLogFileSize(minLogFileSize),
					cesium.WithFileSizeCap([]telem.Size{16, 48, 200}[sequence%3]),
				)
			}
			db := open()
			stop := StartRun(db.Run)
			m := &waitingModel{
				rng:  rand.New(rand.NewPCG(sequence, 7781)),
				db:   db,
				idx:  GenerateChannelKey(),
				keys: [2]cesium.ChannelKey{GenerateChannelKey(), GenerateChannelKey()},
			}
			count := 0
			for s := range 40 {
				// After two parts of one stamp, a clock takes the gap between them as
				// its step, and goes on with the last part. So no such two follow each
				// other, and each part is a stretch.
				least := 1
				if count == 1 {
					least = 2
				}
				count = least + m.rng.IntN(4-least)
				start := len(m.seconds)
				stamps := make([]telem.TimeStamp, 0, count)
				for i := range count {
					m.seconds = append(m.seconds, 100*(s+1)+i)
					m.stretch = append(m.stretch, start)
					stamps = append(stamps, telem.TimeStamp(100*(s+1)+i))
				}
				w := MustSucceed(db.OpenWriter(ctx, m.config(start, m.idx)))
				MustSucceed2(w.Write(
					ctx,
					telem.UnaryFrame(m.idx, telem.NewSeriesSecondsTSV(stamps...)),
					nil,
				))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
			for key := range m.samples {
				m.samples[key] = make([]sampleState, len(m.seconds))
			}
			Expect(m.open(ctx)).To(BeTrue())
			for range 100 {
				if m.w == nil {
					break
				}
				switch n := m.rng.IntN(16); {
				case n < 5:
					m.write(ctx)
				case n < 8:
					m.commit(ctx)
				case n < 13 && m.gap == nil:
					m.openGap(ctx)
				case n < 13:
					m.fill(ctx)
				case n == 13 && (m.next == m.limit || m.rng.IntN(4) == 0):
					m.reopen(ctx)
				case n < 15:
					Expect(m.w.Sync(ctx)).To(Succeed())
				default:
					m.check(ctx, db)
				}
			}
			if m.w != nil {
				m.close(ctx)
			}
			m.check(ctx, db)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			db = open()
			m.check(ctx, db)
			Expect(db.Close(ctx)).To(Succeed())
		},
		entries,
	)
})
