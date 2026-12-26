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
	"runtime"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// partedDB is a database on the pointer log whose switches the spec makes, with parts
// when parted is true.
type partedDB struct {
	*cesium.DB
	fs       fs.FS
	clock    *timetestutil.Clock
	parted   bool
	fileSize telem.Size
	// opts are more options of the next open.
	opts  []cesium.Option
	stop  func()
	heads int
	// taken sees the heads of the last open.
	taken *heads
}

func openPartedDB(ctx context.Context, parted bool) *partedDB {
	GinkgoHelper()
	return openSizedPartedDB(ctx, parted, 800*telem.Byte)
}

// openSizedPartedDB opens a partedDB whose channel files hold at most fileSize bytes,
// so a writer starts a segment each fileSize bytes.
func openSizedPartedDB(
	ctx context.Context,
	parted bool,
	fileSize telem.Size,
) *partedDB {
	GinkgoHelper()
	d := &partedDB{
		fs:       fs.NewMem(),
		clock:    timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)),
		parted:   parted,
		fileSize: fileSize,
		heads:    1,
	}
	d.open(ctx)
	DeferCleanup(func(ctx SpecContext) { d.close(ctx) })
	return d
}

func (d *partedDB) open(ctx context.Context) {
	GinkgoHelper()
	size := telem.Gigabyte
	if d.parted {
		size = telem.Byte
	}
	watch, taken := watchHeads()
	d.taken = taken
	d.DB = MustSucceed(cesium.Open(ctx, "", append([]cesium.Option{
		watch,
		cesium.WithFS(d.fs), heldIdentity(d.fs),
		cesium.WithClock(d.clock),
		cesium.WithLogFileSize(minLogFileSize),
		cesium.WithFileSizeCap(d.fileSize),
		cesium.WithPartSize(size),
	}, d.opts...)...))
	d.stop = StartRun(d.Run)
	awaitSwitchArmed(d.clock)
}

func (d *partedDB) close(ctx context.Context) {
	GinkgoHelper()
	d.stop()
	Expect(d.Close(ctx)).To(Succeed())
}

// switchHead switches the log, which must hold an entry, and waits until the state
// takes the parts of its head.
func (d *partedDB) switchHead() {
	GinkgoHelper()
	d.heads++
	d.clock.Advance(25 * time.Hour)
	d.taken.await(uint64(d.heads))
}

// catchUp sets the head count of d to its newest head, after switches that a full log
// started.
func (d *partedDB) catchUp() {
	GinkgoHelper()
	for _, info := range MustSucceed(d.fs.List("")) {
		var n int
		if _, err := fmt.Sscanf(info.Name(), "%016x.head", &n); err == nil {
			d.heads = max(d.heads, n)
		}
	}
}

// parts returns the names of the part files in rising order.
func (d *partedDB) parts() []string {
	GinkgoHelper()
	var parts []string
	for _, info := range MustSucceed(d.fs.List("")) {
		if strings.HasSuffix(info.Name(), ".part") {
			parts = append(parts, info.Name())
		}
	}
	slices.Sort(parts)
	return parts
}

// reopen opens d again. Its state then names each part of its newest head, and its part
// cache holds nothing.
func (d *partedDB) reopen(ctx context.Context) {
	GinkgoHelper()
	d.close(ctx)
	d.open(ctx)
}

// The keys of the reads over parts: the first samples of data1 take their stamps from
// clock2, which was its index then, and the others from clock1.
const (
	clock1 cesium.ChannelKey = iota + 1
	data1
	data2
	clock2
)

// slotChannels returns clock and each key of data on it, as slotFrame writes them.
func slotChannels(
	clock cesium.ChannelKey,
	data ...cesium.ChannelKey,
) []testutil.Channel {
	chs := make([]testutil.Channel, 0, 1+len(data))
	chs = append(
		chs,
		testutil.Channel{Key: clock, IsIndex: true, DataType: telem.TimestampT},
	)
	for _, key := range data {
		chs = append(chs, testutil.Channel{
			Key: key, Index: clock, DataType: telem.Int64T,
		})
	}
	return chs
}

// slot returns the start of write slot i.
func slot(i int) telem.TimeStamp { return telem.TimeStamp(100*i+1) * telem.SecondTS }

// slotFrame returns a frame of clock and of each key of data in slot i, of n samples at
// stamps that the spec draws from r.
func slotFrame(
	r *rand.Rand,
	i, n int,
	clock cesium.ChannelKey,
	data ...cesium.ChannelKey,
) cesium.Frame {
	stamps := make([]telem.TimeStamp, n)
	stamp := slot(i)
	for j := range stamps {
		stamps[j] = stamp
		stamp += telem.TimeStamp(1+r.IntN(90_000/n)) * telem.MillisecondTS
	}
	fr := telem.UnaryFrame(clock, telem.NewSeries(stamps))
	for _, key := range data {
		values := make([]int64, n)
		for j := range values {
			values[j] = int64(1_000_000*int(key) + 1000*i + j)
		}
		fr = fr.Append(key, telem.NewSeries(values))
	}
	return fr
}

// tail returns the samples of key in fr from sample n on, as a frame, and the stamp of
// the first.
func tail(
	fr cesium.Frame,
	clock, key cesium.ChannelKey,
	n int,
) (telem.TimeStamp, cesium.Frame) {
	stamps := fr.Get(clock).Series[0].Unmarshal[telem.TimeStamp]()
	values := fr.Get(key).Series[0].Unmarshal[int64]()
	return stamps[n], telem.UnaryFrame(key, telem.NewSeries(values[n:]))
}

var _ = Describe("Reads over parts and over the state", func() {
	DescribeTable("Should give the same frames with and without parts",
		func(ctx SpecContext, random uint64) {
			r := rand.New(rand.NewPCG(random, 7724))
			parted, whole := openPartedDB(ctx, true), openPartedDB(ctx, false)
			both := func(f func(d *partedDB)) {
				GinkgoHelper()
				f(parted)
				f(whole)
			}
			writeBoth := func(
				start telem.TimeStamp,
				fr cesium.Frame,
				chs ...testutil.Channel,
			) {
				GinkgoHelper()
				both(func(d *partedDB) {
					GinkgoHelper()
					Expect(write(ctx, d.DB, start, fr, chs...)).To(Succeed())
				})
			}
			slots := 30
			// writeSlot writes each key of keys on clock in slot i, and now and then
			// only the last samples of the first data key, against the stored stamps.
			writeSlot := func(i int, clock cesium.ChannelKey, data ...cesium.ChannelKey) {
				GinkgoHelper()
				fr := slotFrame(r, i, 5+r.IntN(70), clock, data...)
				chs := slotChannels(clock, data...)
				if len(data) == 2 && r.IntN(2) == 0 {
					n := 1 + r.IntN(4)
					start, rest := tail(fr, clock, data[0], n)
					writeBoth(slot(i), fr.ExcludeKeys(data[:1]), chs...)
					writeBoth(start, rest, chs...)
					return
				}
				writeBoth(slot(i), fr, chs...)
			}
			for _, i := range r.Perm(8) {
				writeSlot(i, clock2, data1)
				if r.IntN(2) == 0 {
					writeSlot(i, clock1, data2)
				}
			}
			// The writes after the reopen time data1 on clock1.
			both(func(d *partedDB) {
				GinkgoHelper()
				d.switchHead()
				d.reopen(ctx)
			})
			order := r.Perm(slots - 8)
			for len(order) > 4 {
				n := min(3+r.IntN(4), len(order)-4)
				for _, i := range order[:n] {
					switch r.IntN(4) {
					case 0:
						writeSlot(8+i, clock1, data2)
					default:
						writeSlot(8+i, clock1, data1, data2)
					}
				}
				if r.IntN(2) == 0 {
					writeSlot(8+slots+len(order), clock2)
				}
				order = order[n:]
				both(func(d *partedDB) { GinkgoHelper(); d.switchHead() })
			}
			both(func(d *partedDB) { GinkgoHelper(); d.reopen(ctx) })
			Expect(len(parted.parts())).To(BeNumerically(">=", 3))
			for _, i := range order {
				writeSlot(8+i, clock1, data1, data2)
			}

			stamp := func() telem.TimeStamp {
				return telem.TimeStamp(r.Int64N(int64(slot(slots + 1))))
			}
			bounds := func() telem.TimeRange {
				if r.IntN(4) == 0 {
					return telem.TimeRangeMax
				}
				start := stamp()
				return start.SpanRange(telem.TimeSpan(r.IntN(900)) * telem.Second)
			}
			next := slots + 20
			for iteration := range 24 {
				keys := [][]cesium.ChannelKey{
					{data1}, {data2}, {data1, data2}, {clock1, data1}, {clock2, data1, data2},
				}[r.IntN(5)]
				cfg := cesium.IteratorConfig{
					Channels:      keys,
					Bounds:        bounds(),
					AutoChunkSize: int64(1 + r.IntN(80)),
				}
				switch r.IntN(4) {
				case 0:
					cfg.Reduction = telem.Reduction{Variant: telem.LimitReduction{
						Aggregation: telem.AggregationMinMax,
						PointLimit:  uint32(4 + r.IntN(40)),
					}}
				case 1:
					if !slices.Contains(keys, clock1) &&
						!slices.Contains(keys, clock2) {
						cfg.Timed = keys
					}
				}
				got := MustSucceed(parted.OpenIterator(cfg))
				want := MustSucceed(whole.OpenIterator(cfg))
				var steps []string
				// step runs f on both iterators, and expects the same result, error,
				// and frame.
				step := func(name string, f func(*cesium.Iterator) bool) {
					GinkgoHelper()
					steps = append(steps, name)
					ok := f(want)
					trace := func() string {
						return fmt.Sprintf(
							"iteration %d: %+v: %v",
							iteration,
							cfg,
							steps,
						)
					}
					Expect(f(got)).To(Equal(ok), trace)
					Expect(got.Error() == nil).To(Equal(want.Error() == nil), trace)
				}
				for range 12 {
					switch r.IntN(9) {
					case 0:
						tr := bounds()
						step(
							fmt.Sprintf("SetBounds %v", tr),
							func(i *cesium.Iterator) bool {
								i.SetBounds(tr)
								return true
							},
						)
						step(
							"SeekFirst",
							func(i *cesium.Iterator) bool { return i.SeekFirst(ctx) },
						)
					case 1:
						step(
							"SeekFirst",
							func(i *cesium.Iterator) bool { return i.SeekFirst(ctx) },
						)
					case 2:
						step(
							"SeekLast",
							func(i *cesium.Iterator) bool { return i.SeekLast(ctx) },
						)
					case 3:
						t := stamp()
						step(
							fmt.Sprintf("SeekLE %d", t),
							func(i *cesium.Iterator) bool {
								return i.SeekLE(ctx, t)
							},
						)
					case 4:
						t := stamp()
						step(
							fmt.Sprintf("SeekGE %d", t),
							func(i *cesium.Iterator) bool {
								return i.SeekGE(ctx, t)
							},
						)
					case 5:
						if iteration >= 12 && r.IntN(2) == 0 {
							writeSlot(next, clock1, data1, data2)
							steps = append(steps, fmt.Sprintf("write of slot %d", next))
							next++
							if r.IntN(2) == 0 {
								both(
									func(d *partedDB) { GinkgoHelper(); d.switchHead() },
								)
								steps = append(steps, "switch")
							}
						}
						fallthrough
					default:
						span := cesium.AutoSpan
						if r.IntN(2) == 0 {
							span = telem.TimeSpan(1+r.IntN(400)) * telem.Second
						}
						var gotFrame, wantFrame cesium.Frame
						move := func(i *cesium.Iterator) bool { return i.Next(ctx, span) }
						name := fmt.Sprintf("Next %v", span)
						if r.IntN(3) == 0 {
							move = func(i *cesium.Iterator) bool { return i.Prev(ctx, span) }
							name = fmt.Sprintf("Prev %v", span)
						}
						step(name, func(i *cesium.Iterator) bool {
							ok := move(i)
							if i == got {
								gotFrame = i.Value()
							} else {
								wantFrame = i.Value()
							}
							return ok
						})
						expectSameFrame(gotFrame, wantFrame, func() string {
							return fmt.Sprintf(
								"iteration %d: %+v: %v",
								iteration,
								cfg,
								steps,
							)
						})
					}
				}
				Expect(got.Close() == nil).To(Equal(want.Close() == nil))
			}
		},
		Entry("in case 0", uint64(0)),
		Entry("in case 1", uint64(1)),
		Entry("in case 2", uint64(2)),
		Entry("in case 3", uint64(3)),
		Entry("in case 4", uint64(4)),
		Entry("in case 5", uint64(5)),
	)
})

var _ = Describe("Reads over parts that keep their last load", func() {
	var (
		db  *partedDB
		old cesium.Frame
	)
	// The samples of data1 in slot 0 are in part 1 on clock2, and those in slots 1 to 3
	// on clock1. The read opens on slot 2 alone, so the parts that it reaches do not
	// name clock2.
	BeforeEach(func(ctx SpecContext) {
		db = openPartedDB(ctx, true)
		r := rand.New(rand.NewPCG(1, 7724))
		old = slotFrame(r, 0, 20, clock2, data1)
		Expect(write(ctx, db.DB, slot(0), old, slotChannels(clock2, data1)...)).
			To(Succeed())
		db.switchHead()
		db.reopen(ctx)
		for i := 1; i < 4; i++ {
			fr := slotFrame(r, i, 20, clock1, data1)
			Expect(write(ctx, db.DB, slot(i), fr, slotChannels(clock1, data1)...)).
				To(Succeed())
			db.switchHead()
		}
		// The switch after a seal moves the sealed records to a part.
		Expect(write(
			ctx,
			db.DB,
			slot(4),
			slotFrame(r, 4, 20, clock1, data1),
			slotChannels(clock1, data1)...,
		)).To(Succeed())
		db.switchHead()
		db.reopen(ctx)
	})
	open := func(ctx context.Context) *cesium.Iterator {
		GinkgoHelper()
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{data1},
			Timed:    []cesium.ChannelKey{data1},
			Bounds:   slot(2).Range(slot(3)),
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		return iter
	}
	// cutSlot deletes the samples of slot i from clock and data1.
	cutSlot := func(ctx context.Context, clock cesium.ChannelKey, i int) {
		GinkgoHelper()
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{clock, data1},
			nil,
			slot(i).Range(slot(i+1)),
		)).To(Succeed())
	}
	// cutClock cuts clock1, so the next step of a read on it keeps its last load.
	cutClock := func(ctx context.Context) {
		GinkgoHelper()
		cutSlot(ctx, clock1, 3)
	}
	// readOld moves the bounds of iter to slot 0, and returns the values of data1 and
	// their stamps there.
	readOld := func(
		ctx context.Context,
		iter *cesium.Iterator,
	) ([]int64, []telem.TimeStamp) {
		GinkgoHelper()
		iter.SetBounds(slot(0).Range(slot(1)))
		iter.SeekFirst(ctx)
		var (
			values []int64
			stamps []telem.TimeStamp
		)
		for iter.Next(ctx, cesium.AutoSpan) {
			for _, s := range iter.Value().Get(data1).Series {
				values = append(values, s.Unmarshal[int64]()...)
			}
			for _, s := range iter.Value().Get(clock2).Series {
				stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
			}
		}
		return values, stamps
	}
	expectOld := func(ctx context.Context, iter *cesium.Iterator) {
		GinkgoHelper()
		values, stamps := readOld(ctx, iter)
		Expect(iter.Close()).To(Succeed())
		Expect(values).To(Equal(old.Get(data1).Series[0].Unmarshal[int64]()))
		Expect(stamps).To(Equal(old.Get(clock2).Series[0].Unmarshal[telem.TimeStamp]()))
	}
	expectNone := func(ctx context.Context, iter *cesium.Iterator) {
		GinkgoHelper()
		values, stamps := readOld(ctx, iter)
		Expect(iter.Error()).To(Succeed())
		Expect(iter.Close()).To(Succeed())
		Expect(values).To(BeEmpty())
		Expect(stamps).To(BeEmpty())
	}

	It(
		"Should read an old part on a clock that the bounds did not reach before",
		func(ctx SpecContext) {
			expectOld(ctx, open(ctx))
		},
	)

	It("Should read an old part on such a clock after a delete cut the first clock",
		func(ctx SpecContext) {
			iter := open(ctx)
			cutClock(ctx)
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			expectOld(ctx, iter)
		})

	// switchAway switches the log twice, so the heads after it hold no record that a
	// delete before it took.
	switchAway := func(ctx context.Context) {
		GinkgoHelper()
		db.switchHead()
		fr := slotFrame(rand.New(rand.NewPCG(3, 964)), 5, 20, clock1)
		Expect(write(ctx, db.DB, slot(5), fr, slotChannels(clock1)...)).To(Succeed())
		db.switchHead()
	}

	DescribeTable("Should read no sample of an old part that deletes cut from both "+
		"clocks between the calls of a read", func(ctx SpecContext, away bool) {
		iter := open(ctx)
		cutClock(ctx)
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		cutSlot(ctx, clock2, 0)
		if away {
			switchAway(ctx)
		}
		expectNone(ctx, iter)
	},
		Entry("before a switch", false),
		Entry("after two switches", true),
	)

	It("Should read an old part on such a clock after a range delete between two "+
		"calls empties the bounds", func(ctx SpecContext) {
		iter := open(ctx)
		cutSlot(ctx, clock1, 2)
		switchAway(ctx)
		Expect(iter.SeekFirst(ctx)).To(BeFalse())
		Expect(iter.Error()).To(Succeed())
		expectOld(ctx, iter)
	})

	It(
		"Should fail each call after a Delete of its key, also as the bounds move to an "+
			"old part",
		func(ctx SpecContext) {
			iter := open(ctx)
			deleteKeys(db.DB, data1)
			switchAway(ctx)
			Expect(iter.SeekFirst(ctx)).To(BeFalse())
			Expect(iter.Error()).To(MatchError(cesium.ErrChannelNotFound))
			values, stamps := readOld(ctx, iter)
			Expect(values).To(BeEmpty())
			Expect(stamps).To(BeEmpty())
			Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
		},
	)

	It("Should read no sample of an old part whose clock got other stamps between two "+
		"calls", func(ctx SpecContext) {
		iter := open(ctx)
		cutSlot(ctx, clock2, 0)
		other := slotFrame(rand.New(rand.NewPCG(2, 7724)), 0, 20, clock2)
		Expect(write(ctx, db.DB, slot(0), other, slotChannels(clock2)...)).To(Succeed())
		cutClock(ctx)
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		expectNone(ctx, iter)
	})
})

var _ = Describe("The parts that a read takes", func() {
	var db *partedDB
	chs := withIndex(clock1, data1, telem.Uint8T)
	BeforeEach(func(ctx SpecContext) { db = openPartedDB(ctx, true) })
	stamp := func(i int) telem.TimeStamp { return telem.TimeStamp(i+1) * telem.SecondTS }
	// frame returns n samples of clock1 from sample first on, a second apart, and the
	// samples of data1 there.
	frame := func(first, n int) cesium.Frame {
		stamps, values := make([]telem.TimeStamp, n), make([]uint8, n)
		for i := range n {
			stamps[i], values[i] = stamp(first+i), uint8(first+i)
		}
		return telem.MultiFrame(
			[]cesium.ChannelKey{clock1, data1},
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
		)
	}
	// values returns the samples of data1 that iter reads in its bounds.
	values := func(ctx context.Context, iter *cesium.Iterator) []uint8 {
		GinkgoHelper()
		var out []uint8
		for iter.SeekFirst(ctx); iter.Next(ctx, cesium.AutoSpan); {
			for _, s := range iter.Value().Get(data1).Series {
				out = append(out, s.Unmarshal[uint8]()...)
			}
		}
		Expect(iter.Error()).To(Succeed())
		return out
	}
	samples := func(first, n int) []uint8 {
		return frame(first, n).Get(data1).Series[0].Unmarshal[uint8]()
	}

	It(
		"Should read disjoint bounds concurrently on the same key",
		func(ctx SpecContext) {
			for i := range 6 {
				start := 1000 * i
				Expect(write(ctx, db.DB, stamp(start), frame(start, 20), chs...)).
					To(Succeed())
				db.switchHead()
			}
			db.reopen(ctx)
			done := make(chan struct{}, 8)
			start := make(chan struct{})
			for i := range 8 {
				go func() {
					defer GinkgoRecover()
					defer func() { done <- struct{}{} }()
					<-start
					for j := range 12 {
						first := 4000 * ((i + j) % 2)
						iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
							Channels: []cesium.ChannelKey{data1},
							Bounds:   stamp(first).Range(stamp(first + 20)),
						}))
						got := values(ctx, iter)
						Expect(iter.Close()).To(Succeed())
						Expect(got).To(Equal(samples(first, 20)))
					}
				}()
			}
			close(start)
			for range 8 {
				Eventually(done).Should(Receive())
			}
		},
	)

	It("Should discard the part records of a dropped key before reusing its number",
		func(ctx SpecContext) {
			for _, first := range []int{0, 1000} {
				Expect(write(ctx, db.DB, stamp(first), frame(first, 20), chs...)).
					To(Succeed())
				db.switchHead()
			}
			db.reopen(ctx)
			read := func() []uint8 {
				GinkgoHelper()
				iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
					Channels: []cesium.ChannelKey{data1},
					Bounds:   stamp(0).Range(stamp(20)),
				}))
				got := values(ctx, iter)
				Expect(iter.Close()).To(Succeed())
				return got
			}
			Expect(read()).To(Equal(samples(0, 20)))
			deleteKeys(db.DB, data1)
			Eventually(func() (bool, error) {
				return db.fs.Exists(channelKeyToPath(data1))
			}).Should(BeFalse())
			Expect(read()).To(BeEmpty())
			for _, first := range []int{2000, 3000} {
				Expect(write(ctx, db.DB, stamp(first), frame(first, 20), chs...)).
					To(Succeed())
				db.switchHead()
			}
			Expect(read()).To(BeEmpty())
		})

	It("Should stop at the neighbor that starts at the exclusive end of the bounds",
		func(ctx SpecContext) {
			for i := range 5 {
				first := 1000 * i
				Expect(write(ctx, db.DB, stamp(first), frame(first, 20), chs...)).
					To(Succeed())
				db.switchHead()
			}
			db.reopen(ctx)
			Expect(db.fs.Remove(db.parts()[2])).To(Succeed())
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data1},
				Bounds:   stamp(0).Range(stamp(1000)),
			}))
			Expect(values(ctx, iter)).To(Equal(samples(0, 20)))
			Expect(iter.SeekLast(ctx)).To(BeTrue())
			iter.SetBounds(stamp(0).Range(stamp(2020)))
			Expect(iter.SeekFirst(ctx)).To(BeFalse())
			Expect(iter.Close()).To(MatchError(place.ErrCorrupt))
		})

	It("Should widen the bounds over a new head after an empty read", func(
		ctx SpecContext,
	) {
		for i := range 4 {
			first := 1000 * i
			Expect(write(ctx, db.DB, stamp(first), frame(first, 20), chs...)).
				To(Succeed())
			db.switchHead()
		}
		db.reopen(ctx)
		iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{data1},
			Bounds:   stamp(0).Range(stamp(1000)),
		}))
		Expect(values(ctx, iter)).To(Equal(samples(0, 20)))
		for _, tr := range []telem.TimeRange{
			{},
			stamp(0).Range(telem.TimeStampMin),
		} {
			iter.SetBounds(tr)
			Expect(values(ctx, iter)).To(BeEmpty())
		}
		Expect(write(ctx, db.DB, stamp(4000), frame(4000, 20), chs...)).To(Succeed())
		db.switchHead()
		iter.SetBounds(stamp(3000).Range(stamp(4020)))
		Expect(
			values(ctx, iter),
		).To(Equal(slices.Concat(samples(3000, 20), samples(4000, 20))))
	})

	It("Should read no file of a part that the bounds do not reach",
		func(ctx SpecContext) {
			for i := range 6 {
				first := 1000 * i
				Expect(write(ctx, db.DB, stamp(first), frame(first, 20), chs...)).
					To(Succeed())
				db.switchHead()
			}
			db.reopen(ctx)
			Expect(db.fs.Remove(db.parts()[0])).To(Succeed())
			Expect(db.Read(ctx, telem.TimeRangeMax, data1)).
				Error().To(MatchError(place.ErrCorrupt))
			iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data1},
				Bounds:   stamp(3000).Range(stamp(3020)),
			}))
			Expect(values(ctx, iter)).To(Equal(samples(3000, 20)))
		})

	// writeSplit writes a range of 400 samples of data1 that four segments of clock1
	// time, each in its own part, and then 20 samples of both at 2000 and at 3000.
	writeSplit := func(ctx context.Context) {
		GinkgoHelper()
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock1},
			Types:    testutil.Types(chs...),
			Clock:    clock1,
			Start:    stamp(0),
		}))
		for i := range 4 {
			fr := frame(100*i, 100).KeepKeys(set.New(clock1))
			MustSucceed2(w.Write(ctx, fr, nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			db.switchHead()
		}
		Expect(w.Close(ctx)).To(Succeed())
		fr := frame(0, 400).KeepKeys(set.New(data1))
		Expect(write(ctx, db.DB, stamp(0), fr, chs...)).To(Succeed())
		for _, first := range []int{2000, 3000} {
			Expect(write(ctx, db.DB, stamp(first), frame(first, 20), chs...)).
				To(Succeed())
			db.switchHead()
		}
		db.reopen(ctx)
	}

	DescribeTable(
		"Should read ten samples of a range that four parts of its clock time",
		func(ctx SpecContext, first int) {
			writeSplit(ctx)
			iter := MustOpen(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data1},
				Bounds:   stamp(first).Range(stamp(first + 10)),
			}))
			Expect(values(ctx, iter)).To(Equal(samples(first, 10)))
		},
		Entry("at its start", 0),
		Entry("in its middle", 150),
		Entry("at its end", 390),
	)

	It("Should read a range that the bounds cut when its key drops during a call, and "+
		"fail the next call", func(ctx SpecContext) {
		writeSplit(ctx)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{data1},
			Bounds:   stamp(350).Range(stamp(360)),
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		var (
			out     []uint8
			dropped bool
		)
		Expect(iter.NextChunks(ctx, cesium.AutoSpan, func(fr cesium.Frame) error {
			for _, s := range fr.Get(data1).Series {
				out = append(out, s.Unmarshal[uint8]()...)
			}
			if !dropped {
				dropped = true
				deleteKeys(db.DB, data1)
			}
			return nil
		})).To(BeTrue())
		Expect(out).To(Equal(samples(350, 10)))
		Expect(iter.SeekFirst(ctx)).To(BeFalse())
		Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
	})
})

// The samples of data1 and data2 in slots 0 and 1 are in old parts on clock2, and those
// in the later slots on clock1.
var _ = Describe("Reads of two keys over parts on an old clock", func() {
	DescribeTable(
		"Should give a key the stamps of the old clock at the next call after a delete "+
			"cut the clock and another key on it drops",
		func(ctx SpecContext, cut int, rewritten, apart bool) {
			db := openPartedDB(ctx, true)
			// The other key has the old clock too, or never had it when apart is set.
			r := rand.New(rand.NewPCG(3, 7724))
			writeSlot := func(i int, clock cesium.ChannelKey) cesium.Frame {
				GinkgoHelper()
				keys := []cesium.ChannelKey{data1, data2}
				if apart && clock == clock2 {
					fr := slotFrame(r, i, 20, clock1, data1)
					chs := slotChannels(clock1, data1)
					Expect(write(ctx, db.DB, slot(i), fr, chs...)).
						To(Succeed())
					keys = keys[1:]
				}
				fr := slotFrame(r, i, 20, clock, keys...)
				Expect(write(ctx, db.DB, slot(i), fr, slotChannels(clock, keys...)...)).
					To(Succeed())
				db.switchHead()
				return fr
			}
			old := writeSlot(0, clock2)
			writeSlot(1, clock2)
			// The writes after the reopen time both keys on clock1.
			db.reopen(ctx)
			for i := 2; i < 6; i++ {
				writeSlot(i, clock1)
			}
			db.reopen(ctx)

			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data2},
				Timed:    []cesium.ChannelKey{data2},
				Bounds:   slot(3).Range(slot(4)),
			}))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{clock2, data1, data2},
				nil,
				slot(cut).Range(slot(cut+1)),
			)).To(Succeed())
			if rewritten {
				other := slotFrame(r, cut, 20, clock2)
				Expect(write(ctx, db.DB, slot(cut), other, slotChannels(clock2)...)).
					To(Succeed())
			}
			deleteKeys(db.DB, data1)
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			iter.SetBounds(slot(0).Range(slot(1)))
			iter.SeekFirst(ctx)
			var (
				values []int64
				stamps []telem.TimeStamp
			)
			for iter.Next(ctx, cesium.AutoSpan) {
				for _, s := range iter.Value().Get(data2).Series {
					values = append(values, s.Unmarshal[int64]()...)
				}
				for _, s := range iter.Value().Get(clock2).Series {
					stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
				}
			}
			Expect(iter.Error()).To(Succeed())
			Expect(iter.Close()).To(Succeed())
			if cut == 0 {
				Expect(values).To(BeEmpty())
				Expect(stamps).To(BeEmpty())
				return
			}
			Expect(values).To(Equal(old.Get(data2).Series[0].Unmarshal[int64]()))
			Expect(stamps).
				To(Equal(old.Get(clock2).Series[0].Unmarshal[telem.TimeStamp]()))
		},
		Entry("in another old range", 1, false, false),
		Entry("in another old range that got other stamps", 1, true, false),
		Entry("in the range itself", 0, false, false),
		Entry("in the range itself, which got other stamps", 0, true, false),
		Entry("in another old range, and it never had that clock", 1, false, true),
		Entry(
			"in another old range that got other stamps, and it never had that clock",
			1,
			true,
			true,
		),
	)
})

// expectSameFrame expects got to hold the series of want, with the same data, time
// ranges, and alignments.
func expectSameFrame(got, want cesium.Frame, trace func() string) {
	GinkgoHelper()
	Expect(got.KeysSlice()).To(Equal(want.KeysSlice()), trace)
	gotSeries, wantSeries := got.SeriesSlice(), want.SeriesSlice()
	for i, s := range wantSeries {
		Expect(gotSeries[i].DataType).To(Equal(s.DataType), trace)
		Expect(gotSeries[i].TimeRange).To(Equal(s.TimeRange), trace)
		Expect(gotSeries[i].Alignment).To(Equal(s.Alignment), trace)
		Expect(gotSeries[i].Data).To(Equal(s.Data), trace)
	}
}

var _ = Describe("A frozen key over parts", func() {
	It("Should hold only the windows that it reads", func(ctx SpecContext) {
		if raceEnabled {
			Skip("the race detector adds allocations of its own")
		}
		// One sample fills a file, so each sample of the history is a segment.
		const history = 5000
		db := openSizedPartedDB(ctx, true, 8*telem.Byte)
		chs := slotChannels(clock1, data1)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{clock1, data1},
			Types:    testutil.Types(chs...),
			Clock:    clock1,
			Start:    slot(0),
		}))
		// A write after a full file starts a segment in a new file.
		old := make([]int64, history)
		for j := range history {
			old[j] = int64(j)
			fr := telem.UnaryFrame(clock1, telem.NewSeriesV(slot(0)+telem.TimeStamp(j)))
			fr = fr.Append(data1, telem.NewSeriesV(old[j]))
			MustSucceed2(w.Write(ctx, fr, nil))
			MustSucceed2(w.Commit(ctx, nil))
			select {
			case <-w.SyncDue():
				Expect(w.Sync(ctx)).To(Succeed())
			default:
			}
		}
		Expect(w.Close(ctx)).To(Succeed())
		db.catchUp()
		db.switchHead()
		r := rand.New(rand.NewPCG(4, 964))
		for i := 1; i < 3; i++ {
			fr := slotFrame(r, i, 4, clock1, data1)
			Expect(write(ctx, db.DB, slot(i), fr, chs...)).To(Succeed())
			db.switchHead()
		}
		db.reopen(ctx)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Channels: []cesium.ChannelKey{data1},
			Bounds:   slot(2).Range(slot(3)),
		}))
		DeferCleanup(func() { Expect(iter.Close()).To(Succeed()) })
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{clock1, data1},
			nil,
			slot(1).Range(slot(2)),
		)).To(Succeed())
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		runtime.ReadMemStats(&after)
		// The records of both keys would take about 104 bytes each in memory.
		Expect(
			after.TotalAlloc - before.TotalAlloc,
		).To(BeNumerically("<", 2*history*104))
		iter.SetBounds(slot(0).Range(slot(1)))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		var values []int64
		for iter.Next(ctx, cesium.AutoSpan) {
			for _, s := range iter.Value().Get(data1).Series {
				values = append(values, s.Unmarshal[int64]()...)
			}
		}
		Expect(iter.Error()).To(Succeed())
		Expect(values).To(Equal(old))
	})
})

var _ = Describe("A Delete during the first load of a call", func() {
	// The first load of a read of data1 reads the part of its samples on clock2, and
	// then loads the state again, since that part names a clock that the open did not
	// know. The gate holds the read of the part until the Delete is complete.
	DescribeTable("Should fail the call with ErrChannelNotFound",
		func(ctx SpecContext, call func(context.Context, *cesium.Iterator) error) {
			db := openPartedDB(ctx, true)
			gate := &gateFS{FS: db.fs}
			db.fs = gate
			r := rand.New(rand.NewPCG(1, 7724))
			writeSlot := func(i int, clock cesium.ChannelKey) {
				GinkgoHelper()
				Expect(write(
					ctx,
					db.DB,
					slot(i),
					slotFrame(r, i, 20, clock, data1),
					slotChannels(clock, data1)...,
				)).To(Succeed())
				db.switchHead()
			}
			writeSlot(0, clock2)
			db.reopen(ctx)
			for i := 1; i < 5; i++ {
				writeSlot(i, clock1)
			}
			db.reopen(ctx)
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Channels: []cesium.ChannelKey{data1},
				Bounds:   telem.TimeRangeMax,
			}))
			resume := gate.arm(db.parts()[0])
			ended := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				ended <- call(context.WithoutCancel(ctx), iter)
			}()
			Eventually(gate.waiting).Should(BeClosed())
			deleteKeys(db.DB, data1)
			resume()
			Eventually(ended).Should(Receive(MatchError(cesium.ErrChannelNotFound)))
			Expect(iter.Error()).To(MatchError(cesium.ErrChannelNotFound))
			Expect(iter.Close()).To(MatchError(cesium.ErrChannelNotFound))
		},
		Entry("in a step", func(ctx context.Context, i *cesium.Iterator) error {
			Expect(i.Next(ctx, cesium.AutoSpan)).To(BeFalse())
			return i.Error()
		}),
		Entry("in a step back", func(ctx context.Context, i *cesium.Iterator) error {
			i.SetBounds(telem.TimeRangeMax)
			Expect(i.Prev(ctx, cesium.AutoSpan)).To(BeFalse())
			return i.Error()
		}),
		Entry("in a fixed span", func(ctx context.Context, i *cesium.Iterator) error {
			Expect(i.Next(ctx, telem.TimeSpanMax)).To(BeFalse())
			return i.Error()
		}),
		Entry("in chunks", func(ctx context.Context, i *cesium.Iterator) error {
			_, err := i.NextChunks(ctx, telem.TimeSpanMax, func(cesium.Frame) error {
				return nil
			})
			return err
		}),
		Entry("in a seek", func(ctx context.Context, i *cesium.Iterator) error {
			Expect(i.SeekFirst(ctx)).To(BeFalse())
			return i.Error()
		}),
	)
})
