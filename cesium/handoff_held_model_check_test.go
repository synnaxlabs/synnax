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
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// handoffSlot is the seconds between two starts of a handoffModel, more than it writes
// after one of them.
const handoffSlot = 1000

// handoffModel writes a clock, an int64 channel, and a string channel with one writer,
// which it hands off to starts before and after its samples. A commit can hold a data
// channel back, also over the end of a stretch, and no handoff moves a writer that
// holds one. Each sample holds its second.
type handoffModel struct {
	rng  *rand.Rand
	db   *cesium.DB
	keys []cesium.ChannelKey
	w    *cesium.Writer
	// starts holds the starts that no writer took yet, and next the second of the next
	// sample.
	starts []int
	next   int
	// refused counts the handoffs that failed since the writer held a channel back,
	// moved those that passed, and reopened the starts before the samples of the writer
	// that a new writer took, since no handoff reaches them.
	refused, moved, reopened int
	// held has the samples of each data channel that no commit stored yet, and stored
	// those that one did.
	held, stored [2][]int
}

// config returns the config of a writer from the next start.
func (m *handoffModel) config() cesium.WriterConfig {
	at := m.rng.IntN(len(m.starts))
	m.next = m.starts[at]
	m.starts = slices.Delete(m.starts, at, at+1)
	return cesium.WriterConfig{
		Clock:    m.keys[0],
		Channels: m.keys,
		Start:    telem.TimeStamp(m.next) * telem.SecondTS,
	}
}

func (m *handoffModel) write(ctx context.Context) {
	GinkgoHelper()
	var (
		n      = 1 + m.rng.IntN(4)
		stamps = make([]telem.TimeStamp, n)
		fixed  = make([]int64, n)
		str    = make([]string, n)
	)
	for i := range n {
		stamps[i] = telem.TimeStamp(m.next)
		fixed[i], str[i] = int64(m.next), strconv.Itoa(m.next)
		for j := range m.held {
			m.held[j] = append(m.held[j], m.next)
		}
		m.next++
	}
	MustSucceed2(m.w.Write(ctx, telem.MultiFrame(m.keys, []telem.Series{
		telem.NewSeriesSecondsTSV(stamps...),
		telem.NewSeriesV(fixed...),
		telem.NewSeriesV(str...),
	}), nil))
	sayf("writes %d to %d", m.next-n, m.next-1)
}

// commit commits, or ends the stretch, and holds back the data channel skipped, or none
// when skipped is 2 or more.
func (m *handoffModel) commit(ctx context.Context, end bool, skipped int) {
	GinkgoHelper()
	skip := func(key cesium.ChannelKey) bool {
		return skipped < 2 && key == m.keys[1+skipped]
	}
	sayf("commits, skips %d, ends the stretch: %t", skipped, end)
	if end {
		MustSucceed(m.w.EndDomain(ctx, skip))
		m.next += m.rng.IntN(3)
	} else {
		MustSucceed2(m.w.Commit(ctx, skip))
	}
	for i := range m.held {
		if i != skipped {
			m.stored[i] = append(m.stored[i], m.held[i]...)
			m.held[i] = nil
		}
	}
}

// handOff commits, which holds one data channel back one time of two, and hands the
// channels to a writer at another start. The state must refuse it while the writer
// holds a sample. The writer then goes on, or commits every channel and hands off
// again.
func (m *handoffModel) handOff(ctx context.Context) {
	GinkgoHelper()
	m.commit(ctx, false, m.rng.IntN(4))
	last := m.next
	cfg := m.config()
	cfg.Inheriting = true
	to := MustSucceed(m.db.OpenWriter(ctx, cfg))
	sayf("hands off from %d to %d", last, m.next)
	if len(m.held[0])+len(m.held[1]) > 0 {
		m.refused++
		Expect(
			m.db.Handoff(ctx, m.keys[0], m.w, to),
		).To(beMarked(cesium.ErrHandoffRefused))
		if m.rng.IntN(2) == 0 {
			sayf("goes on at %d", last)
			Expect(to.Close(ctx)).To(Succeed())
			m.next = last
			return
		}
		m.commit(ctx, false, 2)
	}
	err := m.db.Handoff(ctx, m.keys[0], m.w, to)
	Expect(m.w.Close(ctx)).To(Succeed())
	if m.next < last && err != nil {
		// A segment that moves must end before the start of the next writer.
		Expect(err).To(beMarked(cesium.ErrHandoffRefused))
		Expect(to.Close(ctx)).To(Succeed())
		cfg.Inheriting = false
		m.w = MustSucceed(m.db.OpenWriter(ctx, cfg))
		m.reopened++
		return
	}
	Expect(err).ToNot(HaveOccurred())
	m.w = to
	m.moved++
}

// check expects db to read each stored sample at its own stamp, and no other one.
func (m *handoffModel) check(ctx context.Context, db *cesium.DB) {
	GinkgoHelper()
	for i, key := range m.keys[1:] {
		seconds := slices.Sorted(slices.Values(m.stored[i]))
		read := func(tr telem.TimeRange) []int {
			GinkgoHelper()
			var got []int
			for _, s := range MustSucceed(db.Read(ctx, tr, key)).Get(key).Series {
				if i == 0 {
					for _, v := range s.Unmarshal[int64]() {
						got = append(got, int(v))
					}
					continue
				}
				for _, v := range s.Unmarshal[string]() {
					got = append(got, MustSucceed(strconv.Atoi(v)))
				}
			}
			return got
		}
		Expect(read(telem.TimeRangeMax)).To(Equal(seconds), "channel %d", i)
		for _, s := range seconds {
			at := (telem.TimeStamp(s) * telem.SecondTS).SpanRange(telem.Second)
			Expect(read(at)).To(Equal([]int{s}), "channel %d", i)
		}
	}
}

var _ = Describe("Check: a writer that goes to other starts with a channel held back",
	func() {
		const sequences = 64
		entries := make([]TableEntry, 0, sequences)
		for sequence := range uint64(sequences) {
			entries = append(
				entries,
				Entry(fmt.Sprintf("sequence %d", sequence), sequence),
			)
		}
		DescribeTable("Should store each sample of a commit at its own stamp",
			func(ctx SpecContext, sequence uint64) {
				fs := xfs.NewMem()
				open := func() *cesium.DB {
					GinkgoHelper()
					return openDBOnFS(
						ctx,
						fs,
						cesium.WithPointerLog(),
						cesium.WithLogFileSize(minLogFileSize),
						cesium.WithFileSizeCap([]telem.Size{16, 48, 200}[sequence%3]),
					)
				}
				db := open()
				stop := StartRun(db.Run)
				m := &handoffModel{
					rng: rand.New(rand.NewPCG(sequence, 7751)),
					db:  db,
					keys: []cesium.ChannelKey{
						GenerateChannelKey(),
						GenerateChannelKey(),
						GenerateChannelKey(),
					},
				}
				for i := range 100 {
					m.starts = append(m.starts, (i+1)*handoffSlot)
				}
				idx := m.keys[0]
				Expect(db.CreateChannel(
					ctx,
					cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
					cesium.Channel{Key: m.keys[1], Index: idx, DataType: telem.Int64T},
					cesium.Channel{Key: m.keys[2], Index: idx, DataType: telem.StringT},
				)).To(Succeed())
				m.w = MustSucceed(db.OpenWriter(ctx, m.config()))
				for range 80 {
					switch n := m.rng.IntN(16); {
					case n < 7:
						m.write(ctx)
					case n < 10:
						m.commit(ctx, false, m.rng.IntN(4))
					case n == 10:
						m.commit(ctx, true, m.rng.IntN(4))
					case n < 14:
						m.handOff(ctx)
					case n == 14:
						Expect(m.w.Sync(ctx)).To(Succeed())
					default:
						m.check(ctx, db)
					}
				}
				Expect(m.w.Close(ctx)).To(Succeed())
				sayf(
					"refused %d, moved %d, reopened %d",
					m.refused, m.moved, m.reopened,
				)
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
