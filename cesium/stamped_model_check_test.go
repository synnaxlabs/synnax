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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/index"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// stampedModel writes two channels of data against a clock that another writer stamps
// each second from 10 seconds, and holds what the database must store. Sample i of each
// channel lies on stamp i of the clock.
type stampedModel struct {
	rng        *rand.Rand
	db         *cesium.DB
	clock      *cesium.Writer
	data       *cesium.Writer
	idx        cesium.ChannelKey
	fixed, str cesium.ChannelKey
	// stamps counts the written stamps of the first stretch, and visible those that a
	// commit made visible.
	stamps, visible int
	// written counts the samples of each channel. asked and stored count those that a
	// commit asked to store and those that it stored, by channel.
	written       int
	asked, stored map[cesium.ChannelKey]int
	// holds has the channels with samples that no commit stored or dropped.
	holds set.Set[cesium.ChannelKey]
	// ended is true once the clock ended the first stretch, with at least one sample
	// that has no stamp there. The later samples then get no stamp either.
	ended bool
}

func (m *stampedModel) series(
	key cesium.ChannelKey,
	first, last int,
) telem.Series {
	if key == m.fixed {
		v := make([]int64, 0, last-first)
		for i := first; i < last; i++ {
			v = append(v, int64(i))
		}
		return telem.NewSeriesV(v...)
	}
	v := make([]string, 0, last-first)
	for i := first; i < last; i++ {
		v = append(v, strconv.Itoa(i)+strings.Repeat("x", i%5))
	}
	return telem.NewSeriesV(v...)
}

// stamp writes n stamps of the first stretch, and commits them when commit is true.
func (m *stampedModel) stamp(ctx context.Context, n int, commit bool) {
	GinkgoHelper()
	seconds := make([]telem.TimeStamp, 0, n)
	for i := range n {
		seconds = append(seconds, telem.TimeStamp(10+m.stamps+i))
	}
	MustSucceed2(m.clock.Write(
		ctx,
		telem.UnaryFrame(m.idx, telem.NewSeriesSecondsTSV(seconds...)),
		nil,
	))
	m.stamps += n
	if commit {
		MustSucceed2(m.clock.Commit(ctx, nil))
		m.visible = m.stamps
	}
}

func (m *stampedModel) write(ctx context.Context, n int) {
	GinkgoHelper()
	keys := []cesium.ChannelKey{m.fixed, m.str}
	MustSucceed2(m.data.Write(ctx, telem.MultiFrame(keys, []telem.Series{
		m.series(m.fixed, m.written, m.written+n),
		m.series(m.str, m.written, m.written+n),
	}), nil))
	m.written += n
	m.holds.Add(m.fixed, m.str)
}

// commit commits each channel that skips does not hold, and expects the end of the
// stamps of the most samples that a channel stores.
func (m *stampedModel) commit(ctx context.Context, skips ...cesium.ChannelKey) {
	GinkgoHelper()
	skip := func(key cesium.ChannelKey) bool { return slices.Contains(skips, key) }
	skipped := false
	for _, key := range []cesium.ChannelKey{m.fixed, m.str} {
		if skip(key) {
			skipped = skipped || m.holds.Contains(key)
			continue
		}
		m.asked[key] = m.written
		m.stored[key] = min(m.written, m.visible)
		if m.written <= m.visible || m.ended {
			m.holds.Remove(key)
		}
	}
	end := 10 * telem.SecondTS
	if most := max(m.stored[m.fixed], m.stored[m.str]); most > 0 {
		end = telem.TimeStamp(9+most)*telem.SecondTS + 1
	}
	got, held := MustSucceed2(m.data.Commit(ctx, skip))
	Expect(got).To(Equal(end))
	Expect(held).To(Equal(skipped))
}

// end ends the first stretch with every stamp of it committed, and starts another one.
func (m *stampedModel) end(ctx context.Context) {
	GinkgoHelper()
	MustSucceed(m.clock.EndDomain(ctx, nil))
	MustSucceed2(m.clock.Write(
		ctx,
		telem.UnaryFrame(m.idx, telem.NewSeriesSecondsTSV(10000)),
		nil,
	))
	MustSucceed2(m.clock.Commit(ctx, nil))
	m.visible, m.ended = m.stamps, true
}

// check expects each channel to read the samples that the commits stored.
func (m *stampedModel) check(ctx context.Context, db *cesium.DB) {
	GinkgoHelper()
	for _, key := range []cesium.ChannelKey{m.fixed, m.str} {
		var stored []byte
		for _, s := range MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).
			Get(key).Series {
			stored = append(stored, s.Data...)
		}
		var want []byte
		if n := m.stored[key]; n > 0 {
			want = m.series(key, 0, n).Data
		}
		Expect(stored).To(Equal(want), "channel %d", key)
	}
}

// step takes one step of the model.
func (m *stampedModel) step(ctx context.Context) {
	GinkgoHelper()
	switch n := m.rng.IntN(16); {
	case n < 4 && !m.ended:
		m.stamp(ctx, 1+m.rng.IntN(3), m.rng.IntN(3) > 0)
	case n < 8:
		m.write(ctx, 1+m.rng.IntN(4))
	case n < 10:
		m.commit(ctx)
	case n == 10:
		m.commit(ctx, m.fixed)
	case n == 11:
		m.commit(ctx, m.str)
	case n == 12:
		Expect(m.data.Sync(ctx)).To(Succeed())
	case n == 13:
		Expect(m.clock.Sync(ctx)).To(Succeed())
	case n == 14:
		m.check(ctx, m.db)
	case m.written > m.stamps && !m.ended && m.rng.IntN(3) == 0:
		m.end(ctx)
	}
}

var _ = Describe("Check: the samples of a writer of data against a clock that another "+
	"writer stamps", func() {
	entries := make([]TableEntry, 0, 64)
	for sequence := range uint64(64) {
		entries = append(entries, Entry(fmt.Sprintf("sequence %d", sequence), sequence))
	}
	DescribeTable("Should store the stamped samples that a commit of their channel "+
		"asked for, and report the others once", func(ctx SpecContext, sequence uint64) {
		rng := rand.New(rand.NewPCG(sequence, 7605))
		fs := xfs.NewMem()
		var reports []error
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
					reports = append(reports, err)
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
		m := &stampedModel{
			rng:    rng,
			db:     db,
			idx:    GenerateChannelKey(),
			fixed:  GenerateChannelKey(),
			str:    GenerateChannelKey(),
			asked:  map[cesium.ChannelKey]int{},
			stored: map[cesium.ChannelKey]int{},
			holds:  set.New[cesium.ChannelKey](),
		}
		types := testutil.Types(
			testutil.Channel{Key: m.idx, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: m.fixed, Index: m.idx, DataType: telem.Int64T},
			testutil.Channel{Key: m.str, Index: m.idx, DataType: telem.StringT},
		)
		m.clock = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    m.idx,
			Channels: []cesium.ChannelKey{m.idx},
			Start:    10 * telem.SecondTS,
			Types:    types,
		}))
		m.stamp(ctx, 1, true)
		m.data = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{
				Index:     m.idx,
				Keys:      []cesium.ChannelKey{m.fixed, m.str},
				SyncClock: m.clock.Sync,
			}},
			Start: 10 * telem.SecondTS,
			Types: types,
		}))
		for range 80 {
			m.step(ctx)
		}
		closeErr := m.data.Close(ctx)
		lost := map[cesium.ChannelKey]int{}
		for _, key := range []cesium.ChannelKey{m.fixed, m.str} {
			m.stored[key] = max(m.stored[key], min(m.asked[key], m.visible))
			if n := m.asked[key] - m.stored[key]; n > 0 {
				lost[key] = n
			}
		}
		m.check(ctx, db)
		Expect(m.clock.Close(ctx)).To(Succeed())
		closeDB()
		Expect(reports).To(BeEmpty())
		if len(lost) == 0 {
			Expect(closeErr).ToNot(HaveOccurred())
		} else {
			Expect(closeErr).To(MatchError(index.ErrDiscontinuous))
			Expect(droppedCounts(closeErr)).To(Equal(lost))
		}
		db, closeDB = open()
		m.check(ctx, db)
		closeDB()
	}, entries)
})
