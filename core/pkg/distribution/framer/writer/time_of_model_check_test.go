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
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// laterTime is the time of an old sample that an order can hold after every other one.
const laterTime = 1_000_000 * telem.SecondTS

// modelOrder says what a random order of the model holds. In each one, the channels
// form a chain, and each channel after the first takes its times from the one before.
type modelOrder struct {
	// followers is the count of the channels after the first.
	followers int
	// seen makes a time_of writer send one value for each sample of its source that it
	// saw live, stored or not, and at times one for a sample that did not come yet.
	// Without it, the writer picks stored samples, leaves some out, and also sends
	// wrong times.
	seen bool
	// later stores a sample of the first channel at laterTime before the order starts.
	later bool
	// pairs starts the first channel with data of v0.62, which can hold samples that
	// share a time.
	pairs bool
	// beside makes a writer of the first channel also write a second one on its clock,
	// at times that the first channel does not have.
	beside bool
	// taken opens a second writer that stores on each channel of a time_of writer, with
	// more authority.
	taken bool
	// together makes a time_of writer write while the writers of its source go on.
	together bool
	// failing makes some syncs of a segment fail.
	failing bool
	// deletes takes stored samples out of the source while the writers are open.
	deletes bool
	// text gives each time_of writer a second channel, whose samples differ in size.
	text bool
	// small gives the DB files that a few samples fill.
	small bool
}

// modelWriter is one open of a writer of a channel of the chain.
type modelWriter struct {
	name string
	w    *writer.Writer
	auth control.Authority
	mode writer.Mode
	// commits is true when the writer commits each write.
	commits bool
	// start is the start of the writer, and last the time of its last sample, or zero.
	start, last telem.TimeStamp
	// next is the number of the sample of the source that a time_of writer sends a
	// value for next, in an order with seen.
	next int
	// texts is true when the writer writes the text channel too.
	texts bool
	// err is the first error of a call.
	err error
}

// modelSample is a sample that a writer sent. Its value is its number in the channel.
type modelSample struct {
	by   *modelWriter
	time telem.TimeStamp
	// refused is true when the write failed, sure when a commit held the sample, and
	// deleted when a delete could take it.
	refused, sure, deleted bool
}

// modelLink is a channel of the chain.
type modelLink struct {
	key cesium.ChannelKey
	// text is the second channel of the time_of writer, or zero.
	text    cesium.ChannelKey
	samples []modelSample
	// follower is the open time_of writer, and free the open writers with their own
	// time.
	follower *modelWriter
	free     [2]*modelWriter
}

// timeOfModel plays one random order, and finds each value that does not have the time
// that its script sent, and each wrong answer to a write.
type timeOfModel struct {
	modelOrder
	db    *testDB
	disk  xfs.FS
	rng   *rand.Rand
	links []*modelLink
	// besideKey is a second channel on the clock of the first one, and besides holds
	// the times that only it has.
	besideKey cesium.ChannelKey
	besides   []telem.TimeStamp
	syncFails *atomic.Bool
	// options are the options of the DB beside those of each test DB.
	options []cesium.Option
	// pace holds the weight of the calls of each channel, so that one can lag behind.
	pace []int
	// first is the first time that a writer of the first channel can use, and now the
	// last one that one used.
	first, now telem.TimeStamp
	found      []string
	log        []string
}

func (m *timeOfModel) notef(format string, args ...any) {
	m.log = append(m.log, fmt.Sprintf(format, args...))
}

func (m *timeOfModel) fault(kind string) {
	m.notef("FAULT %s", kind)
	m.found = append(m.found, kind)
}

// open opens the DB on the disk of the order, and returns the function that closes it.
func (m *timeOfModel) open(ctx context.Context) func() {
	GinkgoHelper()
	m.db = newTestDBOn(ctx, m.disk, newTestRelay(10_000), m.options...)
	stop := StartRun(m.db.Run)
	return func() {
		GinkgoHelper()
		stop()
		Expect(m.db.DB.Close(ctx)).To(Succeed())
	}
}

// held returns the time of each stored sample of link i, in order.
func (m *timeOfModel) held(ctx context.Context, i int) []telem.TimeStamp {
	GinkgoHelper()
	return m.db.stamps(ctx, m.links[i].key)
}

// keys returns the channels of l.
func (l *modelLink) keys() []cesium.ChannelKey {
	if l.text == 0 {
		return []cesium.ChannelKey{l.key}
	}
	return []cesium.ChannelKey{l.key, l.text}
}

// latest returns the last time of a sample that a writer of l sent.
func (l *modelLink) latest() telem.TimeStamp {
	var latest telem.TimeStamp
	for _, s := range l.samples {
		if !s.refused {
			latest = max(latest, s.time)
		}
	}
	return latest
}

// leads reports whether w has control of l.
func (l *modelLink) leads(w *modelWriter) bool {
	for _, other := range []*modelWriter{l.follower, l.free[0], l.free[1]} {
		if other != nil && other != w && other.auth >= w.auth {
			return false
		}
	}
	return true
}

// record adds samples that w sent at times.
func (l *modelLink) record(
	w *modelWriter,
	times []telem.TimeStamp,
	refused, sure bool,
) {
	for _, t := range times {
		l.samples = append(l.samples, modelSample{
			by: w, time: t, refused: refused, sure: sure && !refused,
		})
	}
	if !refused {
		w.last = times[len(times)-1]
	}
}

// fits reports whether a time_of writer that starts at start can place one value at
// each of times, after the last one that it placed, on the samples of the source at
// held. A time that comes again takes the next sample with it.
func fits(held, times []telem.TimeStamp, start, last telem.TimeStamp) bool {
	if times[0] < start || times[0] <= last {
		return false
	}
	i := 0
	for _, t := range times {
		for i < len(held) && held[i] < t {
			i++
		}
		if i == len(held) || held[i] != t {
			return false
		}
		i++
	}
	return true
}

// framesAt returns a frame for w that holds the values from first on, for each of keys,
// at times.
func framesAt(
	w *writer.Writer,
	times []telem.TimeStamp,
	first int,
	keys ...cesium.ChannelKey,
) frame.Frame {
	values := make([]int64, len(times))
	for i := range values {
		values[i] = int64(first + i)
	}
	var fr frame.Frame
	for _, k := range keys {
		key := channel.Key(k)
		clock := w.Clocks()[key]
		if len(fr.Get(clock).Series) == 0 {
			fr = fr.Append(clock, telem.NewSeriesV(times...))
		}
		fr = fr.Append(key, telem.NewSeriesV(values...))
	}
	return fr
}

func (m *timeOfModel) config(w *modelWriter, i int) writer.Config {
	cfg := controlConfig(w.name, w.auth, channel.Key(m.links[i].key))
	cfg.Mode, cfg.EnableAutoCommit, cfg.Start = w.mode, new(w.commits), w.start
	if m.failing && m.rng.IntN(2) == 0 {
		cfg.AutoIndexPersistInterval = writer.AlwaysIndexPersistOnAutoCommit
	}
	return cfg
}

// openFree opens writer j of link i with its own time. A writer that stores opens
// beside a time_of writer of the link only in an order with taken, since storage can
// refuse the move.
func (m *timeOfModel) openFree(ctx context.Context, i, j int) {
	GinkgoHelper()
	l := m.links[i]
	w := &modelWriter{
		name:    fmt.Sprintf("free %d of c%d", j, i),
		auth:    []control.Authority{200, 250}[j],
		mode:    writer.ModePersistStream,
		commits: m.rng.IntN(2) == 0,
		start:   l.latest() + 1,
	}
	if i == 0 {
		// A writer can start at the last sample of another open one.
		w.start = max(m.first, m.now+telem.TimeStamp(m.rng.IntN(2)))
	}
	if j == 1 && ((l.follower != nil && !m.taken) || m.rng.IntN(2) == 0) {
		w.mode = writer.ModeStreamOnly
	}
	cfg := m.config(w, i)
	if m.beside && i == 0 && j == 0 {
		cfg.Keys = append(cfg.Keys, channel.Key(m.besideKey))
	}
	var err error
	if w.w, err = m.db.svc.Open(ctx, cfg); err != nil {
		m.notef("%s does not open at %d: %v", w.name, w.start, err)
		Expect(i == 0 && w.start == m.now).To(BeTrue(), "%v", m.log)
		return
	}
	l.free[j] = w
	m.notef("%s opens at %d, mode %v, commits %t", w.name, w.start, w.mode, w.commits)
}

// freeTimes returns the times of the next samples of a writer with its own time on link
// i.
func (m *timeOfModel) freeTimes(i int) []telem.TimeStamp {
	if i > 0 {
		return []telem.TimeStamp{m.links[i].latest() + 1}
	}
	times := make([]telem.TimeStamp, 1+m.rng.IntN(3))
	for j := range times {
		m.now += []telem.TimeStamp{
			10 * telem.SecondTS, 10 * telem.SecondTS, 10 * telem.SecondTS,
			6 * telem.SecondTS, 14 * telem.SecondTS, 40 * telem.SecondTS, 1, 3,
		}[m.rng.IntN(8)]
		times[j] = m.now
	}
	return times
}

func (m *timeOfModel) writeFree(i int, w *modelWriter) {
	GinkgoHelper()
	l := m.links[i]
	if !l.leads(w) {
		return
	}
	times, keys := m.freeTimes(i), []cesium.ChannelKey{l.key}
	alone := false
	if m.beside && i == 0 && w == l.free[0] {
		if alone = m.rng.IntN(3) == 0; alone {
			keys = nil
		}
		keys = append(keys, m.besideKey)
	}
	fails := m.failing && m.rng.IntN(4) == 0
	if fails {
		m.syncFails.Store(true)
	}
	authorized, err := w.w.Write(framesAt(w.w, times, len(l.samples), keys...))
	if fails {
		m.syncFails.Store(false)
	}
	m.notef(
		"%s writes from %d at %d, second channel alone %t, syncs fail %t: %v",
		w.name, len(l.samples), times, alone, fails, err,
	)
	if err != nil {
		w.err = err
	}
	if !m.failing && l.follower == nil {
		Expect(err).ToNot(HaveOccurred(), "%v", m.log)
		Expect(authorized).To(BeTrue(), "%v", m.log)
	}
	if alone {
		m.besides = append(m.besides, times...)
		return
	}
	sure := err == nil && w.commits && w.mode == writer.ModePersistStream
	l.record(w, times, err != nil && !m.failing, sure)
}

// openFollower opens the time_of writer of link i at a sample of its source after every
// sample of the link.
func (m *timeOfModel) openFollower(ctx context.Context, i int) {
	GinkgoHelper()
	l := m.links[i]
	if l.free[0] != nil || l.free[1] != nil {
		return
	}
	w := &modelWriter{
		name:    fmt.Sprintf("follower of c%d", i),
		auth:    200,
		mode:    writer.ModePersistStream,
		commits: m.rng.IntN(3) > 0,
	}
	if m.seen {
		if w.next = m.startSeen(ctx, i); w.next < 0 {
			return
		}
		w.start = m.links[i-1].samples[w.next].time
	} else {
		held := m.after(ctx, i, l.latest()+1)
		if len(held) == 0 {
			return
		}
		w.start = held[0]
		if m.rng.IntN(2) == 0 {
			w.start = held[m.rng.IntN(len(held))]
		}
	}
	cfg := m.config(w, i)
	cfg.TimeOf = channel.Key(m.links[i-1].key)
	if l.text != 0 {
		w.texts = true
		cfg.Keys = append(cfg.Keys, channel.Key(l.text))
	}
	var err error
	if w.w, err = m.db.svc.Open(ctx, cfg); err != nil {
		m.notef("%s does not open at %d: %v", w.name, w.start, err)
		if !m.seen && !m.failing {
			m.fault("an open at a stored sample fails")
		}
		return
	}
	m.notef("%s opens at %d, commits %t", w.name, w.start, w.commits)
	l.follower = w
}

// startSeen returns the number of the last stored sample of the source of link i, or of
// one of the last three samples, or -1 with none. Every later sample is stored, or an
// open writer can still commit it.
func (m *timeOfModel) startSeen(ctx context.Context, i int) int {
	GinkgoHelper()
	source, held, latest := m.links[i-1], m.held(ctx, i-1), m.links[i].latest()
	back, start, stored := m.rng.IntN(3), -1, m.rng.IntN(2) == 0
	for n, s := range slices.Backward(source.samples) {
		_, ok := slices.BinarySearch(held, s.time)
		if s.refused || (!ok && (s.by.w == nil || s.by.err != nil ||
			s.by.mode == writer.ModeStreamOnly)) {
			break
		}
		if s.time > latest && s.time < laterTime {
			start = n
			if (stored && ok) || (!stored && back == 0) {
				break
			}
			back--
		}
	}
	return start
}

// after returns the times of the stored samples of the source of link i from from on.
// Most of the time it leaves the sample at laterTime out, since nothing goes on after
// it.
func (m *timeOfModel) after(
	ctx context.Context,
	i int,
	from telem.TimeStamp,
) []telem.TimeStamp {
	GinkgoHelper()
	held := m.held(ctx, i-1)
	first, _ := slices.BinarySearch(held, from)
	end := len(held)
	if m.rng.IntN(8) > 0 {
		end, _ = slices.BinarySearch(held, laterTime)
	}
	return held[first:max(first, end)]
}

// seenTimes returns the times of the next samples that w saw, at most four. At the last
// one it can add the time at which the script expects the next sample.
func (m *timeOfModel) seenTimes(i int, w *modelWriter) []telem.TimeStamp {
	var (
		source = m.links[i-1]
		count  = 1 + m.rng.IntN(4)
		times  = make([]telem.TimeStamp, 0, count)
	)
	for ; w.next < len(source.samples) && len(times) < count; w.next++ {
		if s := source.samples[w.next]; !s.refused {
			times = append(times, s.time)
		}
	}
	if len(times) < count && m.rng.IntN(4) == 0 {
		times = append(times, max(source.latest(), w.last)+10*telem.SecondTS)
	}
	return times
}

// pickTimes returns times for the next write of w: stored samples of its source, some
// of them left out, and in one write of four a time that can be wrong.
func (m *timeOfModel) pickTimes(
	ctx context.Context,
	i int,
	w *modelWriter,
) []telem.TimeStamp {
	GinkgoHelper()
	held, count := m.after(ctx, i, max(w.start, w.last+1)), 1+m.rng.IntN(4)
	times := make([]telem.TimeStamp, 0, count+1)
	for at := m.rng.IntN(6) - 3; at < len(held) && len(times) < count; at++ {
		if at >= 0 {
			times = append(times, held[at])
			at += max(0, m.rng.IntN(5)-2)
		}
	}
	if m.rng.IntN(4) == 0 {
		return m.spoil(i, w, times)
	}
	return times
}

// spoil returns times with one change that can make them wrong.
func (m *timeOfModel) spoil(
	i int,
	w *modelWriter,
	times []telem.TimeStamp,
) []telem.TimeStamp {
	sent := m.links[i-1].samples
	if len(times) == 0 {
		return []telem.TimeStamp{sent[m.rng.IntN(len(sent))].time}
	}
	at := m.rng.IntN(len(times))
	switch pick := m.rng.IntN(8); {
	case pick == 0:
		times[at]++
	case pick == 1:
		times[at]--
	case pick == 2:
		times = slices.Insert(times, at, times[at])
	case pick == 3:
		slices.Reverse(times)
	case pick == 4 && w.last != 0:
		times[0] = w.last
	case pick == 5:
		times[0] = w.start - 1
	case pick == 6 && len(m.besides) > 0:
		times[at] = m.besides[m.rng.IntN(len(m.besides))]
	default:
		times[at] = sent[m.rng.IntN(len(sent))].time
	}
	return times
}

// writeFollower writes the next values of the time_of writer of link i, and checks the
// answer against the samples that the source holds.
func (m *timeOfModel) writeFollower(ctx context.Context, i int) {
	GinkgoHelper()
	l := m.links[i]
	w := l.follower
	if !l.leads(w) {
		return
	}
	var times []telem.TimeStamp
	if m.seen {
		times = m.seenTimes(i, w)
	} else {
		times = m.pickTimes(ctx, i, w)
	}
	if len(times) == 0 {
		return
	}
	before := m.held(ctx, i-1)
	drain(m.db)
	fr := framesAt(w.w, times, len(l.samples), l.key)
	if l.text != 0 {
		fr = fr.Append(channel.Key(l.text), textSeries(len(l.samples), len(times)))
	}
	var err error
	if m.together && i == 1 {
		wrote := make(chan error, 1)
		go func() {
			_, wErr := w.w.Write(fr)
			wrote <- wErr
		}()
		for range 1 + m.rng.IntN(3) {
			m.stepFree(ctx, 0, m.rng.IntN(2))
		}
		Eventually(wrote).Should(Receive(&err))
	} else {
		_, err = w.w.Write(fr)
	}
	m.notef("%s writes from %d at %d: %v", w.name, len(l.samples), times, err)
	fit := fits(before, times, w.start, w.last)
	switch {
	case err == nil && !fit &&
		(!m.together || !fits(m.held(ctx, i-1), times, w.start, w.last)):
		m.fault("a write at a time that the source does not hold is taken")
	case err != nil && fit && !m.failing:
		m.fault("a write at times that the source holds is refused")
	}
	if !m.together {
		m.checkLive(l, times, err != nil)
	}
	if err != nil {
		w.err = err
	}
	refused := err != nil && (!fit || !m.failing)
	l.record(w, times, refused, err == nil && w.commits)
}

// textOf returns the text of value n.
func textOf(n int64) string {
	return strconv.FormatInt(n, 10) + strings.Repeat("x", int(n%5))
}

// textSeries returns the texts of the n values from first on.
func textSeries(first, n int) telem.Series {
	texts := make([]string, n)
	for i := range texts {
		texts[i] = textOf(int64(first + i))
	}
	return telem.NewSeriesV(texts...)
}

// numbersOf returns the values that series holds as numbers or as texts.
func numbersOf(series telem.Series) []int64 {
	GinkgoHelper()
	if series.DataType != telem.StringT {
		return series.Unmarshal[int64]()
	}
	texts := series.Unmarshal[string]()
	values := make([]int64, len(texts))
	for i, text := range texts {
		values[i] = MustSucceed(strconv.ParseInt(strings.TrimRight(text, "x"), 10, 64))
		Expect(text).To(Equal(textOf(values[i])))
	}
	return values
}

// drain takes the frames that the writes of db streamed.
func drain(db *testDB) []frame.Frame {
	GinkgoHelper()
	frames := make([]frame.Frame, 0, len(db.writes.Outlet()))
	for len(db.writes.Outlet()) > 0 {
		var res relay.Response
		Expect(db.writes.Outlet()).To(Receive(&res))
		frames = append(frames, res.Frame)
	}
	return frames
}

// liveTimes returns the time of each value of key in frames, or zero for a value that
// has none.
func liveTimes(frames []frame.Frame, key channel.Key) map[int64]telem.TimeStamp {
	type place struct {
		clock     uint32
		alignment telem.Alignment
	}
	stamps, values := map[place]telem.TimeStamp{}, map[int64]place{}
	for _, fr := range frames {
		for k, series := range fr.Entries() {
			if k == key {
				for i, v := range numbersOf(series) {
					values[v] = place{
						series.Clock, series.Alignment.AddSamples(uint32(i)),
					}
				}
			} else if series.DataType == telem.TimestampT {
				for i, t := range series.Unmarshal[telem.TimeStamp]() {
					at := place{uint32(k), series.Alignment.AddSamples(uint32(i))}
					stamps[at] = t
				}
			}
		}
	}
	times := make(map[int64]telem.TimeStamp, len(values))
	for v, at := range values {
		times[v] = stamps[at]
	}
	return times
}

// checkLive checks the frames that a write of the next values of l at times streamed.
func (m *timeOfModel) checkLive(
	l *modelLink,
	times []telem.TimeStamp,
	refused bool,
) {
	GinkgoHelper()
	frames := drain(m.db)
	for _, key := range l.keys() {
		live := liveTimes(frames, channel.Key(key))
		if refused {
			if len(live) > 0 {
				m.fault("a refused value streams")
			}
			continue
		}
		for i, t := range times {
			got, ok := live[int64(len(l.samples)+i)]
			switch {
			case !ok:
				m.fault("a value that is taken does not stream")
			case got == 0:
				m.fault("a value streams with no time")
			case got != t:
				m.fault("a value streams at a wrong time")
			}
		}
	}
}

// commit commits the open writer w of l.
func (m *timeOfModel) commit(l *modelLink, w *modelWriter) {
	_, authorized, err := w.w.Commit()
	m.notef("%s commits: %t, %v", w.name, authorized, err)
	if err != nil {
		m.failed(w, "a commit", err)
		return
	}
	if !authorized || w.mode != writer.ModePersistStream {
		return
	}
	for n := range l.samples {
		if s := &l.samples[n]; s.by == w && !s.refused {
			s.sure = true
		}
	}
}

func (m *timeOfModel) close(w *modelWriter) {
	err := w.w.Close()
	m.notef("%s closes: %v", w.name, err)
	if err != nil {
		m.failed(w, "a close", err)
	}
	w.w = nil
}

// failed records the error of a call of w, which is a fault when no call before it
// failed and each sync succeeds.
func (m *timeOfModel) failed(w *modelWriter, call string, err error) {
	if w.err == nil && !m.failing {
		m.fault(call + " fails after writes that were taken")
	}
	w.err = err
}

// remove deletes the samples of the first channel in a range around a stored one.
func (m *timeOfModel) remove(ctx context.Context) {
	GinkgoHelper()
	l, held := m.links[0], m.held(ctx, 0)
	if len(held) == 0 {
		return
	}
	at := held[m.rng.IntN(len(held))]
	tr := at.Range(at + telem.TimeStamp(1+m.rng.IntN(20))*telem.SecondTS)
	err := m.db.DeleteTimeRange(ctx, []cesium.ChannelKey{l.key}, nil, tr)
	m.notef("a delete from %d to %d: %v", tr.Start, tr.End, err)
	for n := range l.samples {
		if s := &l.samples[n]; tr.ContainsStamp(s.time) {
			s.deleted = true
		}
	}
}

// step makes one random call.
func (m *timeOfModel) step(ctx context.Context) {
	GinkgoHelper()
	i, pick := m.pace[m.rng.IntN(len(m.pace))], m.rng.IntN(20)
	l := m.links[i]
	switch {
	case i == 0 && m.deletes && pick < 2:
		m.remove(ctx)
	case i == 0:
		m.stepFree(ctx, 0, m.rng.IntN(2))
	case (i < len(m.links)-1 || m.taken) && pick > 13:
		m.stepFree(ctx, i, 1)
	case l.follower == nil:
		m.openFollower(ctx, i)
	case pick == 0 || l.follower.err != nil:
		m.close(l.follower)
		l.follower = nil
	case pick < 5 && !l.follower.commits:
		m.commit(l, l.follower)
	default:
		m.writeFollower(ctx, i)
	}
}

// stepFree makes one random call of writer j of link i, which has its own time.
func (m *timeOfModel) stepFree(ctx context.Context, i, j int) {
	GinkgoHelper()
	l := m.links[i]
	switch w := l.free[j]; {
	case w == nil:
		m.openFree(ctx, i, j)
	case w.err != nil || m.rng.IntN(6) == 0:
		m.close(w)
		l.free[j] = nil
	case !w.commits && w.mode == writer.ModePersistStream && m.rng.IntN(6) == 0:
		m.commit(l, w)
	case i == 0 && !l.leads(w):
		m.lead(l.free[1-j], 100)
		m.lead(w, 250)
		m.writeFree(i, w)
	case i == 0 && m.rng.IntN(6) == 0:
		m.lead(w, []control.Authority{100, 200, 250}[m.rng.IntN(3)])
	default:
		m.writeFree(i, w)
	}
}

// lead gives w the authority auth.
func (m *timeOfModel) lead(w *modelWriter, auth control.Authority) {
	w.auth = auth
	m.notef("%s goes to %d", w.name, w.auth)
	if err := w.w.SetAuthority(writer.Config{
		Authorities: []control.Authority{w.auth},
	}); err != nil {
		m.failed(w, "a change of authority", err)
	}
}

// play makes the calls of the order, and closes the writers in a random order.
func (m *timeOfModel) play(ctx context.Context) {
	GinkgoHelper()
	for i := range m.links {
		for range []int{1, 2, 6}[m.rng.IntN(3)] {
			m.pace = append(m.pace, i)
		}
	}
	for range 30 + 20*m.followers {
		m.step(ctx)
	}
	var open []*modelWriter
	for _, l := range m.links {
		for _, w := range []*modelWriter{l.follower, l.free[0], l.free[1]} {
			if w != nil {
				open = append(open, w)
			}
		}
	}
	for _, j := range m.rng.Perm(len(open)) {
		m.close(open[j])
	}
}

// checkStored checks each channel of each link, as checkChannel does.
func (m *timeOfModel) checkStored(ctx context.Context) {
	GinkgoHelper()
	for i, l := range m.links {
		for _, key := range l.keys() {
			m.checkChannel(ctx, i, key)
		}
	}
}

// checkChannel checks that each stored value of key, a channel of link i, has the time
// that its script sent, that no refused value is stored, and that no committed one is
// missing.
func (m *timeOfModel) checkChannel(ctx context.Context, i int, key cesium.ChannelKey) {
	GinkgoHelper()
	var (
		l      = m.links[i]
		stamps = m.db.stamps(ctx, key)
		values = make([]int64, 0, len(stamps))
	)
	for _, series := range MustSucceed(m.db.Read(ctx, telem.TimeRangeMax, key)).
		Get(key).Series {
		values = append(values, numbersOf(series)...)
	}
	m.notef("c%d stores %d at %d, text %t", i, values, stamps, key == l.text)
	Expect(stamps).To(HaveLen(len(values)), "%v", m.log)
	stored := make(set.Set[int64], len(values))
	for j, v := range values {
		s := l.samples[v]
		if stored.Contains(v) {
			m.fault("a value is stored twice")
		}
		stored.Add(v)
		if s.refused {
			m.fault("a refused value is stored")
		}
		if stamps[j] == s.time {
			continue
		}
		kind := "a wrong stored time"
		if stamps[j] == laterTime {
			kind += ", the one of old data"
		}
		if i > 1 {
			kind += ", in a chain"
		}
		m.notef("value %d is at %d, not at %d", v, stamps[j], s.time)
		m.fault(kind)
	}
	for n, s := range l.samples {
		if key == l.text && !s.by.texts {
			continue
		}
		// A sync that fails takes samples back, and its writer reports it.
		reported := m.failing && s.by.err != nil
		if s.sure && !s.deleted && !reported && !stored.Contains(int64(n)) {
			m.notef("value %d of %s", n, s.by.name)
			m.fault("a committed value is not stored")
		}
	}
}

// storePairs writes data of v0.62 for the first channel to the disk. Some samples share
// a time. A pointer can end inside such a group, and the channel then misses the rest
// of the group, since v0.62 stored no pointer that starts at the last time of another
// one.
func (m *timeOfModel) storePairs() {
	GinkgoHelper()
	var (
		index   = GenerateChannelKey()
		key     = m.links[0].key
		times   = make([]telem.TimeStamp, 6+m.rng.IntN(8))
		at      = 100 * telem.SecondTS
		stamps  []byte
		samples []byte
	)
	for i := range times {
		at += telem.TimeStamp(m.rng.IntN(3)) * telem.SecondTS
		times[i] = at
		stamps = binary.LittleEndian.AppendUint64(stamps, uint64(at))
		samples = binary.LittleEndian.AppendUint64(samples, uint64(i))
	}
	pointer := func(from, to int) oldlayout.Pointer {
		return oldlayout.Pointer{
			TimeRange: times[from].Range(times[to-1] + 1),
			File:      1,
			Offset:    uint32(8 * from),
			Size:      uint32(8 * (to - from)),
		}
	}
	split := 1 + m.rng.IntN(len(times)-1)
	pointers, next := []oldlayout.Pointer{pointer(0, split)}, split
	for next < len(times) && times[next] == times[split-1] {
		next++
	}
	if next < len(times) {
		pointers = append(pointers, pointer(next, len(times)))
	}
	Expect(oldlayout.Write(
		m.disk,
		oldlayout.Key{
			Channel: oldlayout.Channel{
				Name: "time", DataType: telem.TimestampT, Key: index, Index: index,
				IsIndex: true, Version: 3,
			},
			Counter:  1,
			Pointers: []oldlayout.Pointer{pointer(0, len(times))},
			Files:    map[uint16][]byte{1: stamps},
		},
		oldlayout.Key{
			Channel: oldlayout.Channel{
				Name: "data", DataType: telem.Int64T, Key: key, Index: index,
				Version: 3,
			},
			Counter:  1,
			Pointers: pointers,
			Files:    map[uint16][]byte{1: samples},
		},
	)).To(Succeed())
	old := &modelWriter{name: "v0.62"}
	m.links[0].record(old, times, false, false)
	m.first, m.now = 1000*telem.SecondTS, 999*telem.SecondTS
	m.notef("v0.62 stored %d, all but %d to %d", times, split, next)
}

// storeLater stores a sample of the first channel at laterTime.
func (m *timeOfModel) storeLater(ctx context.Context) {
	GinkgoHelper()
	l := m.links[0]
	w := &modelWriter{
		name: "old", auth: 200, mode: writer.ModePersistStream, commits: true,
		start: laterTime,
	}
	w.w = MustSucceed(m.db.svc.Open(ctx, m.config(w, 0)))
	times := []telem.TimeStamp{laterTime}
	Expect(w.w.Write(framesAt(w.w, times, len(l.samples), l.key))).To(BeTrue())
	l.record(w, times, false, true)
	m.close(w)
}

// playOrder plays the order of rng, and returns the faults that it finds and its calls.
func playOrder(ctx context.Context, o modelOrder, rng *rand.Rand) ([]string, []string) {
	GinkgoHelper()
	m := &timeOfModel{
		modelOrder: o,
		rng:        rng,
		disk:       xfs.NewMem(),
		syncFails:  &atomic.Bool{},
		besideKey:  GenerateChannelKey(),
		first:      10 * telem.SecondTS,
		now:        9 * telem.SecondTS,
	}
	if o.failing {
		m.disk = segmentSyncFS{FS: m.disk, failing: m.syncFails}
	}
	if o.small {
		m.options = append(m.options, cesium.WithFileSizeCap(
			[]telem.Size{16, 48, 200}[rng.IntN(3)],
		))
	}
	for range o.followers + 1 {
		m.links = append(m.links, &modelLink{key: GenerateChannelKey()})
	}
	if o.pairs {
		m.storePairs()
	}
	closeDB := m.open(ctx)
	for i, l := range m.links {
		Expect(m.db.CreateChannel(ctx, storedChannel(channel.Key(l.key)))).To(Succeed())
		if o.text && i > 0 {
			l.text = m.db.createStored(ctx, telem.StringT)
		}
	}
	Expect(m.db.CreateChannel(
		ctx, storedChannel(channel.Key(m.besideKey)),
	)).To(Succeed())
	if o.later {
		m.storeLater(ctx)
	}
	m.play(ctx)
	m.checkStored(ctx)
	closeDB()
	m.notef("the DB opens again")
	closeDB = m.open(ctx)
	m.checkStored(ctx)
	closeDB()
	return m.found, m.log
}

// segmentSyncFS fails each Sync of a segment file with EIO while failing holds.
type segmentSyncFS struct {
	xfs.FS
	failing *atomic.Bool
}

func (f segmentSyncFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".seg") {
		return file, err
	}
	return segmentSyncFile{File: file, failing: f.failing}, nil
}

func (f segmentSyncFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return segmentSyncFS{FS: sub, failing: f.failing}, nil
}

type segmentSyncFile struct {
	xfs.File
	failing *atomic.Bool
}

func (f segmentSyncFile) Sync() error {
	if f.failing.Load() {
		return syscall.EIO
	}
	return f.File.Sync()
}

var _ = Describe("Check: the time of a value in random orders of a chain", func() {
	DescribeTable(
		"Should store each value at the time that its script sent, or refuse "+
			"its write",
		func(ctx SpecContext, stream, orders uint64, o modelOrder) {
			faults, first := map[string]int{}, map[string]string{}
			for trial := range orders {
				found, log := playOrder(ctx, o, rand.New(rand.NewPCG(trial, stream)))
				slices.Sort(found)
				for _, kind := range slices.Compact(found) {
					faults[kind]++
					text := fmt.Sprintf("order %d:\n%s", trial, strings.Join(log, "\n"))
					if shortest, ok := first[kind]; !ok || len(text) < len(shortest) {
						first[kind] = text
					}
				}
			}
			Expect(faults).To(BeEmpty(), "%v", first)
		},
		Entry(
			"each sample as seen",
			uint64(1),
			uint64(600),
			modelOrder{followers: 1, seen: true},
		),
		Entry("each sample as seen, in front of old data", uint64(2), uint64(150),
			modelOrder{followers: 1, seen: true, later: true}),
		Entry("each sample as seen, two channels deep", uint64(3), uint64(1000),
			modelOrder{followers: 2, seen: true}),
		Entry("picked samples", uint64(4), uint64(150), modelOrder{followers: 1}),
		Entry("picked samples, in front of old data", uint64(5), uint64(150),
			modelOrder{followers: 1, later: true}),
		Entry("picked samples, with pairs of v0.62", uint64(6), uint64(150),
			modelOrder{followers: 1, pairs: true}),
		Entry(
			"picked samples, with a second channel on the clock",
			uint64(7),
			uint64(150),
			modelOrder{followers: 1, beside: true},
		),
		Entry("picked samples, with deletes", uint64(8), uint64(150),
			modelOrder{followers: 1, deletes: true}),
		Entry("picked samples, with writes at the same time", uint64(9), uint64(150),
			modelOrder{followers: 1, together: true}),
		Entry("picked samples, with syncs that fail", uint64(10), uint64(150),
			modelOrder{followers: 1, failing: true}),
		Entry(
			"picked samples, with another writer that takes the channel",
			uint64(12),
			uint64(150),
			modelOrder{followers: 1, taken: true},
		),
		Entry(
			"picked samples, three channels deep",
			uint64(11),
			uint64(150),
			modelOrder{
				followers: 3, pairs: true, beside: true, later: true, deletes: true,
			},
		),
		Entry("picked samples, in small files", uint64(13), uint64(150),
			modelOrder{followers: 1, small: true}),
		Entry("picked samples, with text in small files", uint64(14), uint64(150),
			modelOrder{followers: 1, small: true, text: true}),
		Entry(
			"each sample as seen, two channels deep, with text in small files",
			uint64(15),
			uint64(150),
			modelOrder{followers: 2, seen: true, small: true, text: true},
		),
	)
})
