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
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// takeoverSlot is the seconds between two starts of a takeoverModel, more than it
// writes after one of them.
const takeoverSlot = 1000

// takeoverWriter is one of the writers of a takeoverModel, on a clock of its own.
type takeoverWriter struct {
	w *cesium.Writer
	// held has the samples of each channel that no commit of w stored yet, and stored
	// those that a commit stored and no sync of w made durable.
	held, stored [2][]int
}

// takeoverModel writes an int64 channel and a string channel with up to three writers,
// which take the channels over from each other. A commit can hold a channel back, also
// over the end of a stretch, and a takeover stores its samples. Each sample holds its
// second.
type takeoverModel struct {
	rng   *rand.Rand
	disk  *fault.FS
	lease clockLease
	db    *cesium.DB
	keys  []cesium.ChannelKey
	open  []*takeoverWriter
	// holder is the writer that claims each channel, or nil once it closed.
	holder [2]*takeoverWriter
	// starts holds the starts that no writer took yet, slot the last one taken, and
	// next the second of the next sample.
	starts     []int
	slot, next int
	// before holds the least next of each channel from before the jumps since its
	// holder stored a sample, where its claim can still be.
	before [2]int
	// durable holds the samples of each channel that a crash keeps, and visible all
	// those that a commit stored.
	durable, visible [2][]int
	// goesOn says of each channel that its holder stored the newest sample before next
	// in its stretch, so its next sample goes on from that one.
	goesOn [2]bool
	// moved counts the takeovers, behind those of a writer that held a channel back,
	// jumped the starts before stored samples, refused the frames that leave out a
	// channel of another writer, taken the samples that deletes took, short the deletes
	// that left a sample of their range, and newer the refused deletes.
	moved, behind, jumped, refused, taken, short, newer int
}

// add opens a writer of both channels from the next sample.
func (m *takeoverModel) add(ctx SpecContext) *takeoverWriter {
	GinkgoHelper()
	t := &takeoverWriter{w: MustSucceed(m.db.OpenWriter(ctx, cesium.WriterConfig{
		Groups:     []cesium.Group{{Keys: m.keys}},
		Start:      telem.TimeStamp(m.next) * telem.SecondTS,
		Inheriting: true,
		Types: map[cesium.ChannelKey]telem.DataType{
			m.keys[0]: telem.Int64T,
			m.keys[1]: telem.StringT,
		},
	}))}
	m.open = append(m.open, t)
	for i := range m.holder {
		if m.holder[i] == nil {
			m.holder[i], m.goesOn[i] = t, false
		}
	}
	return t
}

// any returns one of the open writers, or a new one.
func (m *takeoverModel) any(ctx SpecContext) *takeoverWriter {
	GinkgoHelper()
	if n := len(m.open); n == 0 || (n < 3 && m.rng.IntN(4) == 0) {
		return m.add(ctx)
	}
	return m.open[m.rng.IntN(len(m.open))]
}

// write writes up to four samples of the channels that t claims, and of those that no
// writer claims, which t then claims. It skips the others.
func (m *takeoverModel) write(ctx SpecContext, t *takeoverWriter) {
	GinkgoHelper()
	var (
		n      = 1 + m.rng.IntN(4)
		stamps = make([]telem.TimeStamp, n)
		fixed  = make([]int64, n)
		texts  = make([]string, n)
		wrote  [2]bool
	)
	for i := range m.holder {
		if m.holder[i] == nil {
			m.holder[i], m.goesOn[i] = t, false
		}
		wrote[i] = m.holder[i] == t
	}
	if !wrote[0] && !wrote[1] {
		return
	}
	if wrote[0] != wrote[1] && m.rng.IntN(8) == 0 {
		m.refuse(ctx, t)
		return
	}
	for i := range n {
		stamps[i] = telem.TimeStamp(m.next)
		fixed[i], texts[i] = int64(m.next), strconv.Itoa(m.next)
		for j := range wrote {
			if wrote[j] {
				t.held[j] = append(t.held[j], m.next)
			}
		}
		m.next++
	}
	MustSucceed2(t.w.Write(ctx, telem.MultiFrame(
		[]cesium.ChannelKey{t.w.Clocks()[0], m.keys[0], m.keys[1]},
		[]telem.Series{
			telem.NewSeriesSecondsTSV(stamps...),
			telem.NewSeriesV(fixed...),
			telem.NewSeriesV(texts...),
		},
	), func(key cesium.ChannelKey) bool {
		i := slices.Index(m.keys, key)
		return i >= 0 && !wrote[i]
	}))
	sayf("writer %d writes %d to %d of %v", m.at(t), m.next-n, m.next-1, wrote)
}

// refuse expects t to refuse a frame without the channel that another writer holds, and
// to keep only what it committed. The channel that t holds is then free.
func (m *takeoverModel) refuse(ctx SpecContext, t *takeoverWriter) {
	GinkgoHelper()
	missing := 0
	if m.holder[0] == t {
		missing = 1
	}
	sayf("writer %d writes no series of %d", m.at(t), m.keys[missing])
	refusal := SatisfyAll(
		MatchError(validate.ErrValidation),
		MatchError(ContainSubstring(fmt.Sprintf(
			"channel <%d>: frame has no series for the channel, but has one for a "+
				"channel that shares its timestamps",
			m.keys[missing],
		))),
	)
	held := telem.NewSeriesV(int64(m.next))
	if missing == 0 {
		held = telem.NewSeriesV(strconv.Itoa(m.next))
	}
	Expect(t.w.Write(ctx, telem.MultiFrame(
		[]cesium.ChannelKey{t.w.Clocks()[0], m.keys[1-missing]},
		[]telem.Series{telem.NewSeriesSecondsTSV(telem.TimeStamp(m.next)), held},
	), nil)).Error().To(refusal)
	Expect(t.w.Close(ctx)).To(refusal)
	m.closed(t)
	m.refused++
}

func (m *takeoverModel) at(t *takeoverWriter) int { return slices.Index(m.open, t) }

// store moves the held samples of each channel of t but skipped to the stored ones.
func (m *takeoverModel) store(t *takeoverWriter, skipped int) {
	for i := range t.held {
		if i != skipped {
			if n := len(t.held[i]); n > 0 {
				last := t.held[i][n-1]
				m.goesOn[i] = m.holder[i] == t && last >= m.slot && last < m.next
			}
			t.stored[i] = append(t.stored[i], t.held[i]...)
			m.visible[i] = append(m.visible[i], t.held[i]...)
			t.held[i] = nil
		}
	}
}

// sync makes the stored samples of t durable.
func (m *takeoverModel) sync(t *takeoverWriter) {
	for i := range t.stored {
		m.durable[i] = append(m.durable[i], t.stored[i]...)
		t.stored[i] = nil
	}
}

// commit commits t, or ends its stretch, and holds back the channel skipped, or none
// when skipped is 2 or more.
func (m *takeoverModel) commit(
	ctx SpecContext,
	t *takeoverWriter,
	end bool,
	skipped int,
) {
	GinkgoHelper()
	skip := func(key cesium.ChannelKey) bool {
		return skipped < 2 && key == m.keys[skipped]
	}
	sayf("writer %d commits, skips %d, ends: %t", m.at(t), skipped, end)
	if end {
		MustSucceed(t.w.EndDomain(ctx, skip))
		m.next += m.rng.IntN(3)
	} else {
		MustSucceed2(t.w.Commit(ctx, skip))
	}
	m.store(t, skipped)
	for i := range m.holder {
		if end && m.holder[i] == t {
			m.goesOn[i] = false
		}
	}
}

// remove deletes a range of one or both of the channels. The DB may refuse it only when
// a channel with a writer also holds newer samples in the range.
func (m *takeoverModel) remove(ctx SpecContext) {
	GinkgoHelper()
	first, end := max(m.next-m.rng.IntN(40), 0), m.next+m.rng.IntN(10)
	switch m.rng.IntN(4) {
	case 0:
		end = first + 1 + m.rng.IntN(10)
	case 1:
		first, end = 0, 200*takeoverSlot
	}
	picked := [][]int{{0}, {1}, {0, 1}}[m.rng.IntN(3)]
	var (
		keys       = make([]cesium.ChannelKey, len(picked))
		may, needs bool
	)
	for j, i := range picked {
		keys[j] = m.keys[i]
		from := m.next
		if !m.goesOn[i] {
			from = min(from, m.before[i])
		}
		newer := m.holder[i] != nil && slices.ContainsFunc(
			m.visible[i],
			func(s int) bool { return s >= from && s < end },
		)
		may = may || newer
		needs = needs || newer && m.goesOn[i] && m.newest(i) >= first
	}
	tr := (telem.TimeStamp(first) * telem.SecondTS).
		Range(telem.TimeStamp(end) * telem.SecondTS)
	clocks := MustSucceed(m.db.Clocks(ctx, keys, tr))
	sayf("deletes %d to %d of %v", first, end, picked)
	if err := m.db.DeleteTimeRange(ctx, keys, clocks, tr); err != nil {
		Expect(err).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("the channel also holds newer data from")),
		))
		Expect(may).To(BeTrue(), "refused with no newer samples: %v", m.visible)
		m.newer++
		m.check(ctx)
		return
	}
	Expect(needs).To(BeFalse(), "deleted newer samples too: %v", m.visible)
	for i, left := range m.read(ctx, m.db) {
		if slices.Contains(picked, i) {
			m.removed(i, first, end, left)
			continue
		}
		Expect(left).To(Equal(m.sorted(i)), "channel %d", i)
	}
}

// newest returns the newest sample of channel i before next, or -1 with none.
func (m *takeoverModel) newest(i int) int {
	newest := -1
	for _, s := range m.visible[i] {
		if s < m.next {
			newest = max(newest, s)
		}
	}
	return newest
}

// removed expects left to be what a delete from first to end leaves of channel i, and
// drops the other samples. The delete can end early, and then leaves the samples from
// there on. It leaves each one that is not durable, and the one that a writer goes on
// from. Of the others it can leave only the last durable one before them.
func (m *takeoverModel) removed(i, first, end int, left []int) {
	GinkgoHelper()
	var (
		all     = m.sorted(i)
		in      = func(s int) bool { return s >= first && s < end }
		unsaved = func(s int) bool { return !slices.Contains(m.durable[i], s) }
		kept    = slices.DeleteFunc(
			slices.Clone(left),
			func(s int) bool { return !in(s) },
		)
		bound = end
	)
	if len(kept) > 0 {
		bound = kept[0]
		m.short++
	}
	Expect(left).To(Equal(slices.DeleteFunc(slices.Clone(all), func(s int) bool {
		return s >= first && s < bound
	})), "channel %d", i)
	newest := m.newest(i)
	saved := newest
	if at := slices.IndexFunc(all, unsaved); at >= 0 {
		Expect(all[at]).To(Or(BeNumerically(">=", end), BeNumerically("<", first),
			BeNumerically(">=", bound)), "channel %d", i)
		saved = all[max(at-1, 0)]
	}
	if len(kept) > 0 {
		Expect(bound).To(BeNumerically(">=", saved), "channel %d of %v", i, all)
	}
	if m.goesOn[i] && in(newest) {
		Expect(left).To(ContainElement(newest), "channel %d", i)
	}
	gone := func(s int) bool { return !slices.Contains(left, s) }
	m.taken += len(all) - len(left)
	m.visible[i] = slices.DeleteFunc(m.visible[i], gone)
	m.durable[i] = slices.DeleteFunc(m.durable[i], gone)
}

// takeover moves one or both of the channels of a writer to another one.
func (m *takeoverModel) takeover(ctx SpecContext) {
	GinkgoHelper()
	first := m.rng.IntN(2)
	from := m.holder[first]
	if from == nil {
		return
	}
	if m.rng.IntN(2) == 0 {
		m.commit(ctx, from, false, m.rng.IntN(3))
	}
	to := m.any(ctx)
	if to == from {
		if len(m.open) == 3 {
			return
		}
		to = m.add(ctx)
	}
	var (
		moved []cesium.ChannelKey
		both  = m.rng.IntN(2) == 0
	)
	for i := range m.holder {
		if m.holder[i] == from && (i == first || both) {
			moved = append(moved, m.keys[i])
			m.holder[i] = to
		}
	}
	sayf("writer %d takes %v over from writer %d", m.at(to), moved, m.at(from))
	Expect(m.db.Takeover(ctx, from.w, to.w, moved...)).To(Succeed())
	m.moved++
	if len(from.held[0])+len(from.held[1]) > 0 {
		m.behind++
	}
	m.store(from, 2)
	m.sync(from)
	for i := range m.holder {
		if m.holder[i] == to && slices.Contains(moved, m.keys[i]) {
			m.goesOn[i] = false
		}
	}
}

// close closes t, which drops the samples that no commit stored.
func (m *takeoverModel) close(ctx SpecContext, t *takeoverWriter) {
	GinkgoHelper()
	sayf("closes writer %d", m.at(t))
	Expect(t.w.Close(ctx)).To(Succeed())
	m.closed(t)
}

// closed makes the stored samples of t durable, and frees its channels.
func (m *takeoverModel) closed(t *takeoverWriter) {
	m.sync(t)
	m.open = slices.DeleteFunc(
		m.open,
		func(o *takeoverWriter) bool { return o == t },
	)
	for i := range m.holder {
		if m.holder[i] == t {
			m.holder[i], m.goesOn[i] = nil, false
		}
	}
}

// jump goes on at a start that no writer took, after it closes every writer, or ends
// the stretch of each one.
func (m *takeoverModel) jump(ctx SpecContext, closes bool) {
	GinkgoHelper()
	for closes && len(m.open) > 0 {
		m.close(ctx, m.open[0])
	}
	for _, t := range m.open {
		m.commit(ctx, t, true, 2)
	}
	for i := range m.before {
		if m.goesOn[i] || m.next < m.before[i] {
			m.before[i] = m.next
		}
		if len(m.open) == 0 {
			m.before[i] = math.MaxInt
		}
	}
	at := m.rng.IntN(len(m.starts))
	if m.starts[at] < m.next {
		m.jumped++
	}
	m.slot, m.next, m.goesOn = m.starts[at], m.starts[at], [2]bool{}
	m.starts = slices.Delete(m.starts, at, at+1)
	sayf("goes on at %d with %d writers", m.next, len(m.open))
}

// read returns the samples that db reads of each channel, after it checks that each one
// alone is at its second.
func (m *takeoverModel) read(ctx SpecContext, db *cesium.DB) (all [2][]int) {
	GinkgoHelper()
	for i, key := range m.keys {
		read := func(tr telem.TimeRange) []int {
			GinkgoHelper()
			got := []int{}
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
		all[i] = read(telem.TimeRangeMax)
		for _, s := range all[i] {
			at := (telem.TimeStamp(s) * telem.SecondTS).SpanRange(telem.Second)
			Expect(read(at)).To(Equal([]int{s}), "channel %d", i)
		}
	}
	return all
}

// sorted returns the samples of channel i that a commit stored, in order.
func (m *takeoverModel) sorted(i int) []int {
	sorted := append([]int{}, m.visible[i]...)
	slices.Sort(sorted)
	return sorted
}

// check expects the DB to read each stored sample once and no other one.
func (m *takeoverModel) check(ctx SpecContext) {
	GinkgoHelper()
	for i, got := range m.read(ctx, m.db) {
		Expect(got).To(Equal(m.sorted(i)), "channel %d", i)
	}
}

// crash expects a DB on an image of the disk after a power loss to read each durable
// sample, and no sample twice or that no commit stored.
func (m *takeoverModel) crash(ctx SpecContext, opts []cesium.Option) {
	GinkgoHelper()
	cfg := fault.CrashConfig{RunKey: m.rng.Uint64()}
	if m.rng.IntN(3) > 0 {
		cfg.DataSurvivalRate, cfg.TornRate, cfg.EntrySurvivalRate = 0.5, 0.5, 0.5
		cfg.EntriesOrdered = m.rng.IntN(2) == 0
	}
	sayf("crashes with %+v", cfg)
	img := openDBOnFS(ctx, MustSucceed(m.disk.Crash(cfg)), opts...)
	img.SetRecordedClocks(nil)
	stop := GoRun(ctx, img.Run)
	for i, got := range m.read(ctx, img) {
		Expect(slices.IsSorted(got)).To(BeTrue(), "channel %d: %v", i, got)
		Expect(slices.Compact(slices.Clone(got))).To(HaveLen(len(got)))
		for _, s := range m.durable[i] {
			Expect(slices.Contains(got, s)).To(BeTrue(),
				"channel %d lost %d of %v", i, s, got)
		}
		for _, s := range got {
			Expect(slices.Contains(m.visible[i], s)).To(BeTrue(),
				"channel %d reads %d, which no commit stored", i, s)
		}
	}
	Expect(stop()).To(Succeed())
	Expect(img.Close(ctx)).To(Succeed())
}

var _ = Describe("Writers that take channels over from each other", func() {
	const sequences = 64
	entries := make([]TableEntry, 0, sequences)
	for sequence := range uint64(sequences) {
		entries = append(entries, Entry(fmt.Sprintf("sequence %d", sequence), sequence))
	}
	DescribeTable(
		"Should store each sample of a commit once at its own stamp, keep each durable "+
			"one through a crash, and go on through deletes, which leave what they need",
		func(ctx SpecContext, sequence uint64) {
			m := &takeoverModel{
				rng:  rand.New(rand.NewPCG(sequence, 7751)),
				disk: MustSucceed(fault.New(fault.Config{})),
				keys: []cesium.ChannelKey{GenerateChannelKey(), GenerateChannelKey()},
			}
			opts := []cesium.Option{
				cesium.WithRandom(rand.NewPCG(1, 2)),
				cesium.WithClockKeys(m.lease.take),
				cesium.WithFileSizeCap([]telem.Size{16, 48, 200}[sequence%3]),
			}
			open := func() func() {
				GinkgoHelper()
				m.db = openDBOnFS(ctx, m.disk, opts...)
				m.db.SetRecordedClocks(nil)
				return StartRun(m.db.Run)
			}
			stop := open()
			for i := range 100 {
				m.starts = append(m.starts, (i+1)*takeoverSlot)
			}
			m.jump(ctx, true)
			for range 100 {
				switch n := m.rng.IntN(23); {
				case n < 8:
					m.write(ctx, m.any(ctx))
				case n < 11:
					m.commit(ctx, m.any(ctx), false, m.rng.IntN(4))
				case n == 11:
					m.commit(ctx, m.any(ctx), true, m.rng.IntN(4))
				case n < 15:
					m.takeover(ctx)
				case n == 15:
					t := m.any(ctx)
					Expect(t.w.Sync(ctx)).To(Succeed())
					m.sync(t)
				case n == 16:
					m.close(ctx, m.any(ctx))
				case n == 17 && m.rng.IntN(3) == 0:
					m.jump(ctx, m.rng.IntN(2) == 0)
				case n == 18:
					m.crash(ctx, opts)
				case n > 19:
					m.remove(ctx)
				default:
					m.check(ctx)
				}
			}
			for len(m.open) > 0 {
				m.close(ctx, m.open[0])
			}
			sayf("moved %d, %d with a channel held back, jumped back %d, refused %d, "+
				"deleted %d samples, left one of the range %d times, refused %d deletes",
				m.moved, m.behind, m.jumped, m.refused, m.taken, m.short, m.newer)
			m.check(ctx)
			m.crash(ctx, opts)
			stop()
			Expect(m.db.Close(ctx)).To(Succeed())
			stop = open()
			m.check(ctx)
			stop()
			Expect(m.db.Close(ctx)).To(Succeed())
		},
		entries,
	)
})
