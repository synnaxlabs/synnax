// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// historyReadStride and windowReadStride take one of this many reads of each table
// entry, since each read compiles its calculations, and all of them take minutes. They
// are below the count of reads of a set of calculations, so each set gets its turn, and
// each entry starts at reads of its own. One takes every read.
const (
	historyReadStride = 229
	windowReadStride  = 151
)

// readTurn is one write of a session: a sample at each of seconds.
type readTurn struct {
	session int
	seconds []float64
}

// values returns scale times each second of t.
func (t readTurn) values(scale float32) []float32 {
	values := make([]float32, len(t.seconds))
	for i, s := range t.seconds {
		values[i] = scale * float32(s)
	}
	return values
}

// historyRead is one way to read the bounds from from to to. A read with a span takes
// steps of it, and one with none takes steps of chunk samples. A back read goes from to
// to from.
type historyRead struct {
	from, to float64
	chunk    int64
	span     telem.TimeSpan
	back     bool
}

func (r historyRead) String() string {
	return fmt.Sprintf(
		"%v s to %v s, chunk %d, span %v, back %v",
		r.from, r.to, r.chunk, r.span, r.back,
	)
}

// historyReads returns each way of the table to read the bounds of its data.
func historyReads() []historyRead {
	reads := make([]historyRead, 0, 304)
	for _, from := range []float64{0, 1, 3, 8, 8.5, 10.5, 15, 28} {
		for _, to := range []float64{33, 100} {
			for _, chunk := range []int64{0, 1, 2, 3, 4, 7, 16, 100} {
				reads = append(reads, historyRead{from: from, to: to, chunk: chunk})
			}
			for _, span := range []telem.TimeSpan{
				700 * telem.Millisecond, telem.Second, 3 * telem.Second,
				5 * telem.Second, 13 * telem.Second, telem.TimeSpanMax,
			} {
				reads = append(reads, historyRead{from: from, to: to, span: span})
			}
			for _, chunk := range []int64{0, 1, 3, 16} {
				reads = append(
					reads, historyRead{from: from, to: to, chunk: chunk, back: true},
				)
			}
			reads = append(reads, historyRead{
				from: from, to: to, span: 3 * telem.Second, back: true,
			})
		}
	}
	return reads
}

// Every read of a table entry reads the same stored data. table_in holds its second at
// each stamp of the turns, and table_slow holds 100 times its second at 0.5 s and then
// every 2 s, on a clock of its own, so it always has a sample to hold. In an old case,
// a v0.62 Core stored both, and calculations read the index table_in_time by its name.
var _ = Describe("Check: each history read of calculations gives the same samples",
	func() {
		var (
			node        testutil.Node
			iteratorSvc *iterator.Service
			channelSvc  *channel.Service
			creator     calctestutil.Creator
		)
		BeforeEach(func(ctx SpecContext) {
			node = testutil.NewNode(ctx)
			iteratorSvc, channelSvc, creator.Calculation = openServices(ctx, node)
			creator.DB, creator.Channel = node.DB, channelSvc
		})
		DescribeTable(
			"Should give each stored stamp once, with the value of its samples",
			func(ctx SpecContext, entry int, old bool, turns, slowTurns []readTurn) {
				in := createTurned(ctx, node, channelSvc, "table_in", old)
				slow := createTurned(ctx, node, channelSvc, "table_slow", old)
				store := storeTurns
				if old {
					store = storeOldTurns
				}
				store(ctx, node, in, 1, turns)
				store(ctx, node, slow, 100, slowTurns)
				stored := storedSeconds(turns)
				held := func(s float32) float32 {
					return 100 * (2*float32(int((s-0.5)/2)) + 0.5)
				}
				// A float32 rounds the nanoseconds of a stamp, so stamp is not exactly
				// the second.
				stamp := func(s float32) float32 {
					return float32(s*1000000000) / 1000000000
				}
				type calc struct {
					name, expression string
					primary          string
					value            func(float32) float32
				}
				var (
					names = make(map[channel.Key]string)
					byKey = make(map[channel.Key]func(float32) float32)
					keys  channel.Keys
					// owns holds the clock of each calculation that has a clock of its
					// own.
					owns  = make(map[channel.Key]channel.Key)
					named = map[string]channel.Key{
						"table_in": in.Key(), "table_slow": slow.Key(),
					}
				)
				for _, c := range []calc{
					{"double", "table_in * 2", "", func(s float32) float32 { return 2 * s }},
					{"nested", "double + 1", "", func(s float32) float32 { return 2*s + 1 }},
					{"sibling", "table_in + 7", "", func(s float32) float32 { return s + 7 }},
					{
						"both", "table_in + double", "",
						func(s float32) float32 { return 3 * s },
					},
					{
						"stamp", "f32(table_in_time) / 1000000000.0", "",
						func(s float32) float32 { return stamp(s) },
					},
					{
						"stamped", "table_in + stamp", "",
						func(s float32) float32 { return s + stamp(s) },
					},
					{
						"joined", "table_in + table_slow", "table_in",
						func(s float32) float32 { return s + held(s) },
					},
					{
						"joined_calc", "double + table_slow", "double",
						func(s float32) float32 { return 2*s + held(s) },
					},
					{"scaled", "table_slow * 2", "", nil},
					{
						"joined_held", "table_in + scaled", "table_in",
						func(s float32) float32 { return s + 2*held(s) },
					},
				} {
					if !old && strings.HasPrefix(c.name, "stamp") {
						continue
					}
					cfg := calctestutil.Calculation{
						Handle:     c.name,
						DataType:   telem.Float32T,
						Expression: "return " + c.expression,
					}
					if c.primary != "" {
						cfg.Primary = new(named[c.primary])
					}
					ch := MustSucceed(creator.Create(ctx, cfg))
					named[c.name] = ch.Key()
					if c.value == nil {
						continue
					}
					names[ch.Key()], byKey[ch.Key()] = c.name, c.value
					keys = append(keys, ch.Key())
					if c.name == "both" || c.name == "stamped" {
						owns[ch.Key()] = compiler.OwnClock(ch.Key())
					}
				}
				checkReads(
					ctx, iteratorSvc, readSets(keys, 8), names, owns,
					entry*historyReadStride/4, historyReadStride,
					func(
						key channel.Key,
						r historyRead,
						_ []telem.TimeStamp,
						_ []float32,
					) (wantStamps []telem.TimeStamp, wantValues []float32) {
						for _, s := range stored {
							if s >= r.from && s < r.to {
								wantStamps = append(wantStamps, secs(s))
								wantValues = append(wantValues, byKey[key](float32(s)))
							}
						}
						return wantStamps, wantValues
					},
				)
			},
			Entry("of one session", SpecTimeout(time.Minute), 0, false,
				[]readTurn{{0, span(1, 40)}},
				[]readTurn{{0, everyTwo(0, 30)}},
			),
			Entry("of one session with gaps", SpecTimeout(time.Minute), 1, false,
				[]readTurn{{0, span(1, 9)}, {1, span(14, 14)}, {2, span(20, 45)}},
				[]readTurn{{0, everyTwo(0, 30)}},
			),
			Entry("of two sessions in turn", SpecTimeout(time.Minute), 2, false,
				[]readTurn{
					{0, span(1, 7)},
					{1, span(8, 12)},
					{0, span(13, 13)},
					{1, span(14, 14)},
					{0, span(15, 23)},
					{1, span(24, 29)},
					{0, span(30, 40)},
				},
				[]readTurn{{0, everyTwo(0, 30)}},
			),
			Entry("of one v0.62 session with gaps", SpecTimeout(time.Minute), 1, true,
				[]readTurn{{0, span(1, 9)}, {1, span(14, 14)}, {2, span(20, 45)}},
				[]readTurn{{0, everyTwo(0, 30)}},
			),
			Entry("of v0.62 sessions with no gap", SpecTimeout(time.Minute), 2, true,
				[]readTurn{{0, span(1, 7)}, {1, span(8, 23)}, {0, span(24, 40)}},
				[]readTurn{{0, everyTwo(0, 30)}},
			),
			Entry(
				"of three sessions in turn with gaps",
				SpecTimeout(time.Minute),
				3,
				false,
				[]readTurn{
					{0, span(1, 6)},
					{1, span(9, 11)},
					{2, span(12, 12)},
					{0, span(20, 27)},
					{1, span(28, 33)},
					{2, span(40, 45)},
				},
				[]readTurn{
					{0, everyTwo(0, 4)},
					{1, everyTwo(5, 12)},
					{0, everyTwo(13, 13)},
					{1, everyTwo(14, 30)},
				},
			),
		)
	},
)

// readSets returns the sets of keys that a table reads: each key alone, all of them in
// two orders, and shuffles sets of two to four of them.
func readSets(keys channel.Keys, shuffles int) []channel.Keys {
	sets := make([]channel.Keys, 0, 2*len(keys))
	for _, key := range keys {
		sets = append(sets, channel.Keys{key})
	}
	back := slices.Clone(keys)
	slices.Reverse(back)
	sets = append(sets, keys, back)
	random := rand.New(rand.NewPCG(7653, 1))
	for range shuffles {
		set := slices.Clone(keys)
		random.Shuffle(len(set), func(i, j int) {
			set[i], set[j] = set[j], set[i]
		})
		sets = append(sets, set[:2+random.IntN(3)])
	}
	return sets
}

// storedSeconds returns each second of turns, in turn order.
func storedSeconds(turns []readTurn) []float64 {
	var seconds []float64
	for _, t := range turns {
		seconds = append(seconds, t.seconds...)
	}
	return seconds
}

// checkReads reads each of sets with one of each stride reads of historyReads, from
// the read at next, and fails with the first faults of each set. names and owns are as
// in readSet. want returns the stamps and values that key must have in the read r,
// given the stamps and values that the read gave for it.
func checkReads(
	ctx SpecContext,
	svc *iterator.Service,
	sets []channel.Keys,
	names map[channel.Key]string,
	owns map[channel.Key]channel.Key,
	next, stride int,
	want func(
		key channel.Key,
		r historyRead,
		stamps []telem.TimeStamp,
		values []float32,
	) ([]telem.TimeStamp, []float32),
) {
	GinkgoHelper()
	var wrong []string
	count := 0
	for _, set := range sets {
		label := make([]string, len(set))
		for i, key := range set {
			label[i] = names[key]
		}
		for _, r := range historyReads() {
			if next++; next%stride != 0 {
				continue
			}
			count++
			fail := func(format string, args ...any) {
				wrong = append(wrong, fmt.Sprintf(
					"[%s] %v: %s",
					strings.Join(label, " "),
					r,
					fmt.Sprintf(format, args...),
				))
			}
			stamps, values, ok := readSet(ctx, svc, set, names, owns, r, fail)
			if !ok {
				continue
			}
			for _, key := range set {
				wantStamps, wantValues := want(key, r, stamps[key], values[key])
				if !slices.Equal(stamps[key], wantStamps) {
					got := make([]float64, len(stamps[key]))
					for i, t := range stamps[key] {
						got[i] = float64(t) / float64(telem.Second)
					}
					fail(
						"%s has %d stamps, not %d: %v",
						names[key], len(got), len(wantStamps), got,
					)
				} else if !slices.Equal(values[key], wantValues) {
					fail(
						"%s has values %v, not %v",
						names[key], values[key], wantValues,
					)
				}
			}
		}
	}
	expectNoFaults(wrong, count)
}

// expectNoFaults fails with the first faults in wrong of each set of calculations, and
// when the table took too few of its count reads.
func expectNoFaults(wrong []string, count int) {
	GinkgoHelper()
	AddReportEntry("reads", count)
	Expect(count).To(BeNumerically(">", 15))
	// The first two faults of each set of calculations.
	var shown []string
	seen := make(map[string]int)
	for _, w := range wrong {
		set, _, _ := strings.Cut(w, "]")
		if seen[set]++; seen[set] <= 2 && len(shown) < 24 {
			shown = append(shown, w)
		}
	}
	Expect(wrong).To(BeEmpty(), "%d faults in %d reads, the first:\n%s",
		len(wrong), count, strings.Join(shown, "\n"))
}

// readSet reads the calculations of set with r and returns the stamps and the values
// of each, in stamp order. names holds the name of each calculation, and owns holds the
// clock of each calculation that has a clock of its own. It calls fail with each fault
// of the read, and returns false when a series has no stamps.
func readSet(
	ctx SpecContext, svc *iterator.Service,
	set channel.Keys,
	names map[channel.Key]string,
	owns map[channel.Key]channel.Key,
	r historyRead,
	fail func(format string, args ...any),
) (map[channel.Key][]telem.TimeStamp, map[channel.Key][]float32, bool) {
	GinkgoHelper()
	iter, step := openRead(ctx, svc, set, r)
	var (
		stamps      = make(map[channel.Key][]telem.TimeStamp)
		values      = make(map[channel.Key][]float32)
		timed       = true
		span, steps = readSteps(r)
	)
	var private []channel.Key
	for i := 0; ; i++ {
		if i == steps {
			if r.span == 0 {
				fail("no end after %d steps", steps)
			}
			break
		}
		if !step(span) {
			if r.span == 0 {
				break
			}
			continue
		}
		private = appendPrivate(private, iter.Value(), set, names, owns, fail)
		for _, key := range set {
			timed = appendSamples(iter.Value(), key, stamps, values) &&
				timed
		}
	}
	if err := iter.Error(); err != nil {
		fail("error %v", err)
	}
	Expect(iter.Close()).To(Succeed())
	if len(private) > 0 {
		fail("the frames hold the private keys %v", private)
	}
	if !timed {
		fail("a series has no stamps")
		return nil, nil, false
	}
	if r.back {
		// A back read gives the last step first.
		for _, key := range set {
			sort.Stable(byStamp{stamps[key], values[key]})
		}
	}
	return stamps, values, true
}

// openRead opens the iterator of r over keys and seeks it to the start of r. It returns
// the iterator and the function that takes its next step.
func openRead(
	ctx SpecContext,
	svc *iterator.Service,
	keys channel.Keys,
	r historyRead,
) (*iterator.Iterator, func(telem.TimeSpan) bool) {
	GinkgoHelper()
	iter := MustSucceed(svc.Open(ctx, iterator.Config{
		Keys:      keys,
		Bounds:    telem.TimeRange{Start: secs(r.from), End: secs(r.to)},
		ChunkSize: r.chunk,
	}))
	seek, step := iter.SeekFirst, iter.Next
	if r.back {
		seek, step = iter.SeekLast, iter.Prev
	}
	Expect(seek()).To(BeTrue())
	return iter, step
}

// readSteps returns the span of each step of r and the most steps that it takes.
func readSteps(r historyRead) (telem.TimeSpan, int) {
	if r.span == 0 {
		return iterator.AutoSpan, 200
	}
	// A step over a gap holds no sample, and does not end the read.
	if r.span == telem.TimeSpanMax {
		return r.span, 2
	}
	return r.span, int(60*telem.Second/r.span) + 2
}

// appendPrivate appends each key of fr and of its clocks that is of no stored channel,
// which is each key below 2^20, to keys. The own clock of a calculation of set is not
// private. It calls fail with the name in names of each calculation in owns that has a
// series not on its own clock.
func appendPrivate(
	keys []channel.Key,
	fr framer.Frame,
	set channel.Keys,
	names map[channel.Key]string,
	owns map[channel.Key]channel.Key,
	fail func(format string, args ...any),
) []channel.Key {
	ofRead := func(k channel.Key) bool {
		return slices.ContainsFunc(set, func(c channel.Key) bool {
			return owns[c] == k
		})
	}
	for key, s := range fr.Entries() {
		clock := channel.Key(s.Clock)
		if own, ok := owns[key]; ok && s.Len() > 0 && clock != own {
			fail("%s is on the clock %v, not %v", names[key], clock, own)
		}
		for _, k := range []channel.Key{key, clock} {
			if k != 0 && k < 1<<20 && !ofRead(k) {
				keys = append(keys, k)
			}
		}
	}
	return keys
}

// byStamp sorts values by their stamps.
type byStamp struct {
	stamps []telem.TimeStamp
	values []float32
}

func (b byStamp) Len() int           { return len(b.stamps) }
func (b byStamp) Less(i, j int) bool { return b.stamps[i] < b.stamps[j] }
func (b byStamp) Swap(i, j int) {
	b.stamps[i], b.stamps[j] = b.stamps[j], b.stamps[i]
	b.values[i], b.values[j] = b.values[j], b.values[i]
}

// everyTwo returns the seconds 0.5, 2.5, and so on from position first to last.
func everyTwo(first, last int) []float64 {
	var out []float64
	for i := first; i <= last; i++ {
		out = append(out, 2*float64(i)+0.5)
	}
	return out
}

// createTurned creates a float32 channel named name. An old one has an index of its
// own, as in v0.62.
func createTurned(
	ctx SpecContext,
	node testutil.Node,
	svc *channel.Service,
	name string,
	old bool,
) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{Handle: name, DataType: telem.Float32T}
	if old {
		index := channel.Channel{
			Handle: name + "_time", DataType: telem.TimestampT,
		}
		channeltestutil.Create(ctx, node.DB, svc, &index)
	}
	channeltestutil.Create(ctx, node.DB, svc, &ch)
	return ch
}

// storeOldTurns writes scale times its second to ch at the stamps of turns, on the
// clock of its index, as a v0.62 Core stored them.
func storeOldTurns(
	ctx SpecContext,
	node testutil.Node,
	ch channel.Channel,
	scale float32,
	turns []readTurn,
) {
	GinkgoHelper()
	var index channel.Channel
	Expect(gorp.BindValue(gorp.NewRetrieve[channel.Key, *channel.Channel]().
		Where(gorp.Match(func(_ gorp.Context, c *channel.Channel) (bool, error) {
			return c.Handle == ch.Handle+"_time", nil
		})), &index).
		Exec(ctx, node.DB)).To(Succeed())
	clock, key := uint32(index.Key()), uint32(ch.Key())
	keys := []cesium.ChannelKey{clock, key}
	for _, t := range turns {
		w := MustSucceed(node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Types: map[cesium.ChannelKey]telem.DataType{
				clock: telem.TimestampT,
				key:   telem.Float32T,
			},
			Clock: clock,
			Start: secs(t.seconds[0]),
		}))
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stampsAt(t.seconds...)),
			telem.NewSeries(t.values(scale)),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Close(ctx)).To(Succeed())
	}
}

// storeTurns writes scale times its second to ch at the stamps of turns. Each session
// has one writer, open over all turns.
func storeTurns(
	ctx SpecContext,
	node testutil.Node,
	ch channel.Channel,
	scale float32,
	turns []readTurn,
) {
	GinkgoHelper()
	writers := make(map[int]*framer.Writer)
	for _, t := range turns {
		if writers[t.session] == nil {
			name := fmt.Sprintf("%s_%d", ch.Handle, t.session)
			writers[t.session] = MustSucceed(node.Framer.OpenWriter(
				ctx,
				framer.WriterConfig{
					Keys:           channel.Keys{ch.Key()},
					Start:          secs(t.seconds[0]),
					Sync:           new(true),
					Authorities:    []control.Authority{10},
					ControlSubject: control.Subject{Name: name},
				},
			))
		}
	}
	for _, t := range turns {
		w := writers[t.session]
		authority := func(a control.Authority) {
			GinkgoHelper()
			Expect(w.SetAuthority(framer.WriterConfig{
				Authorities: []control.Authority{a},
			})).To(Succeed())
		}
		authority(200)
		Expect(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
			[]telem.Series{
				telem.NewSeries(stampsAt(t.seconds...)),
				telem.NewSeries(t.values(scale)),
			},
		))).To(BeTrue())
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
		authority(10)
	}
	for _, w := range writers {
		Expect(w.Close()).To(Succeed())
	}
}

// appendSamples appends the value of key at each stamp of fr to values[key] and
// stamps[key]. It returns false when a series of key has no stamps in fr for its
// alignments.
func appendSamples(
	fr framer.Frame,
	key channel.Key,
	stamps map[channel.Key][]telem.TimeStamp,
	values map[channel.Key][]float32,
) bool {
	for _, d := range fr.Get(key).Series {
		if d.Len() == 0 {
			continue
		}
		bounds, found := d.AlignmentBounds(), false
		for _, t := range fr.Get(channel.Key(d.Clock)).Series {
			held := t.AlignmentBounds()
			if held.Lower > bounds.Lower || bounds.Upper > held.Upper {
				continue
			}
			from := int(bounds.Lower - held.Lower)
			stamps[key] = append(
				stamps[key],
				t.Unmarshal[telem.TimeStamp]()[from:from+int(d.Len())]...,
			)
			found = true
			break
		}
		if !found {
			return false
		}
		values[key] = append(values[key], d.Unmarshal[float32]()...)
	}
	return true
}
