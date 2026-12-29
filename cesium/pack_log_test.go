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
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/rewrite"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// noiseSamples returns n random samples of 8 bytes, which no method shrinks.
func noiseSamples(n int) telem.Series {
	r := rand.New(rand.NewPCG(11, 12))
	return packedSamples(n, func(int) int64 { return int64(r.Uint64()) })
}

var _ = Describe("Packing on the pointer log", func() {
	const (
		// block is the count of samples of 8 bytes in a block of a segment.
		block = 1 << 13
		// far is a position whose stamp is past the span bound of a segment that starts
		// at 0, so a write there seals the segment.
		far = 1 << 22
	)
	var (
		fs      xfs.FS
		db      *cesium.DB
		stop    func()
		errs    *errorLog
		clock   xtime.Clock
		gc      rewrite.GCConfig
		checked bool
		// extra holds the options that a spec adds.
		extra     []cesium.Option
		room      atomic.Int64
		idx, data cesium.ChannelKey
	)
	BeforeEach(func() {
		fs, errs, clock, checked = xfs.NewMem(), &errorLog{}, xtime.Real, false
		gc, extra = rewrite.GCConfig{Rate: 1 << 30}, nil
		room.Store(math.MaxInt64)
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		DeferCleanup(func() { fs, db, stop = nil, nil, nil })
	})
	open := func(ctx context.Context) {
		GinkgoHelper()
		opts := []cesium.Option{
			cesium.WithFS(fs),
			heldIdentity(fs),
			cesium.WithClock(clock),
			cesium.WithGCConfig(gc),
			cesium.WithRewriteRoom(
				func() telem.Size { return telem.Size(room.Load()) },
			),
			errs.handler(),
		}
		if checked {
			opts = append(opts, cesium.WithReadsChecked())
		}
		db = MustOpenContext(cesium.Open(ctx, "", append(opts, extra...)...))
		stop = StartRun(db.Run)
	}
	closeDB := func(ctx context.Context) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	}
	JustBeforeEach(func(ctx SpecContext) { open(ctx) })

	stamp := func(i int) telem.TimeStamp { return telem.TimeStamp(i+1) * telem.SecondTS }
	// write writes values to data from sample first on, in commits of per samples, with
	// stamps one second apart.
	write := func(ctx context.Context, first, per int, values telem.Series) {
		GinkgoHelper()
		n, size := int(values.Len()), int(values.DataType.Density())
		keys := []cesium.ChannelKey{idx, data}
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys,
			Clock:    idx,
			Start:    stamp(first),
			Types:    testutil.Types(withIndex(idx, data, values.DataType)...),
		}))
		for i := 0; i < n; i += per {
			end := min(i+per, n)
			stamps := make([]telem.TimeStamp, end-i)
			for j := range stamps {
				stamps[j] = stamp(first + i + j)
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps),
				{DataType: values.DataType, Data: values.Data[i*size : end*size]},
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
		}
		Expect(w.Close(ctx)).To(Succeed())
	}
	// seal writes one sample at position first, which seals the segments before it.
	seal := func(ctx context.Context, first int, dt telem.DataType) {
		GinkgoHelper()
		write(ctx, first, 1, telem.Series{
			DataType: dt, Data: make([]byte, dt.Density()),
		})
	}
	// files returns a function that returns the sizes of the segment files of key.
	files := func(key cesium.ChannelKey) func() []int64 {
		return func() []int64 { return segmentSizes(fs, key) }
	}
	// largest returns the size of the largest segment file of data.
	largest := func() int64 { return slices.Max(files(data)()) }
	// encoded waits until n segments of the clock are progressions in one block. The
	// segments wait for their try in the order of their Seal, so each segment of data
	// before the last of those clocks had its try.
	encoded := func(n int) {
		GinkgoHelper()
		Eventually(func() int { return lo.Count(files(idx)(), 65_540) }).
			Should(Equal(n))
	}
	deleteRange := func(
		ctx context.Context,
		first, end int,
		keys ...cesium.ChannelKey,
	) {
		GinkgoHelper()
		tr := stamp(first).Range(stamp(end))
		Expect(db.DeleteTimeRange(ctx, keys, nil, tr)).To(Succeed())
	}
	// expectSamples expects the samples of data from first up to end to be want.
	expectSamples := func(ctx context.Context, first, end int, want []byte) {
		GinkgoHelper()
		tr := stamp(first).Range(stamp(end))
		var got []byte
		for _, s := range MustSucceed(db.Read(ctx, tr, data)).Get(data).Series {
			got = append(got, s.Data...)
		}
		Expect(slices.Equal(got, want)).To(BeTrue(), "samples %d to %d", first, end)
	}
	// slow returns n samples of a sensor that changes every 40 samples.
	slow := func(n int) telem.Series {
		return packedSamples(n, func(i int) float64 { return float64(i / 40 % 700) })
	}

	DescribeTable("Should pack a sealed segment, and read each sample of it as before",
		func(ctx SpecContext, readsChecked bool, values telem.Series) {
			closeDB(ctx)
			checked = readsChecked
			open(ctx)
			n, size := int(values.Len()), int(values.DataType.Density())
			write(ctx, 0, 10_000, values)
			raw := largest()
			seal(ctx, far, values.DataType)
			Eventually(largest).Should(BeNumerically("<=", raw*4/5+65_540))
			Eventually(files(data)).Should(HaveLen(2), "the raw file goes")
			r := rand.New(rand.NewPCG(7, 8))
			for range 2 {
				expectSamples(ctx, 0, n, values.Data)
				for range 50 {
					from := r.IntN(n)
					end := min(n, from+1+r.IntN(1<<r.IntN(17)))
					expectSamples(ctx, from, end, values.Data[from*size:end*size])
				}
				closeDB(ctx)
				open(ctx)
			}
			Expect(errs.sent()).To(BeEmpty())
		},
		Entry("of a slow sensor", false, slow(200_000)),
		Entry("of a slow sensor, checked", true, slow(200_000)),
		Entry("of a valve", false, packedSamples(200_000, func(i int) uint8 {
			return uint8(i / 5_000 % 2)
		})),
		Entry("of a counter", false, packedSamples(200_000, func(i int) int64 {
			return int64(i)*7 + int64(i*i%13)
		})),
		Entry("of a 16-bit state", false, packedSamples(200_000, func(i int) uint16 {
			return uint16(i * i % 5)
		})),
		Entry("of a sensor with noise in some blocks", false,
			packedSamples(200_000, func(i int) float32 {
				if i/50_000 == 1 {
					return math.Float32frombits(uint32(i) * 2_654_435_761)
				}
				return float32(i / 3_000)
			})),
	)

	DescribeTable("Should keep noise raw, and not try it again after an open",
		func(ctx SpecContext, blocks, tries int) {
			closeDB(ctx)
			counted := countFS{
				FS:      fs,
				counted: strconv.FormatUint(uint64(data), 10),
				reads:   &atomic.Int64{},
				creates: &atomic.Int64{},
			}
			fs = counted
			open(ctx)
			noise := noiseSamples(blocks * block)
			write(ctx, 0, 1<<16, noise)
			// This raw segment waits behind the noise.
			write(ctx, far, 1<<16, noiseSamples(2*block))
			seal(ctx, 2*far, telem.Int64T)
			encoded(2)
			Eventually(func() int64 { return counted.creates.Load() }).
				Should(BeEquivalentTo(3 + tries + 1))
			Eventually(files(data)).Should(HaveLen(3), "no try left a file")
			before := files(data)()
			closeDB(ctx)
			open(ctx)
			counted.reads.Store(0)
			// The pass that this delete starts has nothing to do.
			deleteRange(ctx, 0, 1, idx, data)
			Consistently(counted.reads.Load).Should(BeZero())
			Expect(files(data)()).To(ConsistOf(before))
			expectSamples(ctx, 1, blocks*block, noise.Data[8:])
			Expect(errs.sent()).To(BeEmpty())
		},
		Entry("with one try of a short segment", 5, 1),
		Entry("with no file for a long segment, whose samples do not shrink", 80, 0),
	)

	DescribeTable("Should write no other file of a type that no method takes",
		func(ctx SpecContext, dt telem.DataType) {
			closeDB(ctx)
			counted := countFS{
				FS:      fs,
				counted: strconv.FormatUint(uint64(data), 10),
				reads:   &atomic.Int64{},
				creates: &atomic.Int64{},
			}
			fs = counted
			open(ctx)
			samples := telem.Series{
				DataType: dt, Data: make([]byte, 3*block*int(dt.Density())),
			}
			write(ctx, 0, 1<<16, samples)
			seal(ctx, far, dt)
			encoded(1)
			closeDB(ctx)
			Expect(counted.creates.Load()).To(BeEquivalentTo(2))
		},
		Entry("UUIDs", telem.UUIDT),
	)

	Describe("Deletes", func() {
		const n = 60 * block
		var (
			values telem.Series
			packed int64
		)
		JustBeforeEach(func(ctx SpecContext) {
			r := rand.New(rand.NewPCG(1, 2))
			values = packedSamples(n, func(int) float64 {
				return float64(r.IntN(1 << 10))
			})
			write(ctx, 0, 1<<16, values)
			raw := largest()
			seal(ctx, far, telem.Float64T)
			Eventually(largest).Should(BeNumerically("<", raw/2))
			Eventually(files(data)).Should(HaveLen(2))
			packed = largest()
		})

		DescribeTable("Should pack the rest again, as the preview says",
			func(ctx SpecContext, first, end int) {
				preview := MustSucceed(db.PreviewDelete(
					ctx, []cesium.ChannelKey{data}, nil,
					[]telem.TimeRange{stamp(first).Range(stamp(end))}, nil,
				))
				Expect(preview.Freed).To(BeNumerically(">", 0))
				deleteRange(ctx, first, end, data)
				left := packed - int64(preview.Freed)
				Eventually(largest).Should(BeNumerically("~", left, 2*65_540))
				Eventually(files(data)).Should(HaveLen(2))
				want := slices.Concat(values.Data[:first*8], values.Data[end*8:])
				for range 2 {
					expectSamples(ctx, 0, n, want)
					closeDB(ctx)
					open(ctx)
				}
				Expect(errs.sent()).To(BeEmpty())
			},
			Entry("after a delete of the first half", 0, n/2),
			Entry("after a delete of the middle", n/4, 3*n/4),
			Entry("after a delete of most of the end", n/8, n),
		)

		It(
			"Should keep the file when a delete takes too little",
			func(ctx SpecContext) {
				tr := stamp(0).Range(stamp(n / 20))
				preview := MustSucceed(db.PreviewDelete(
					ctx, []cesium.ChannelKey{data}, nil, []telem.TimeRange{tr}, nil,
				))
				Expect(preview.Size).To(BeNumerically(">", 0))
				Expect(preview.Freed).To(BeZero())
				before := segmentFiles(fs, data)
				deleteRange(ctx, 0, n/20, data)
				Consistently(func() map[string]int64 { return segmentFiles(fs, data) }).
					Should(Equal(before))
				expectSamples(ctx, 0, n, values.Data[n/20*8:])
			},
		)
	})

	Describe("Room", func() {
		BeforeEach(func() { room.Store(0) })

		It("Should pack only what four fifths of its raw size have room for, and the "+
			"rest at the next pass with room", func(ctx SpecContext) {
			large, small := slow(20*block), slow(5*block)
			write(ctx, 0, 1<<16, large)
			write(ctx, far, 1<<16, small)
			seal(ctx, 2*far, telem.Float64T)
			whole := []int64{20 * 65_540, 5 * 65_540}
			Consistently(files(data)).Should(ContainElements(whole))
			// The large segment waits longest, and it does not hold up the small one.
			room.Store(5 * 65_536 * 4 / 5)
			deleteRange(ctx, 2*far, 2*far+1, data)
			Eventually(files(data)).Should(SatisfyAll(
				ContainElement(whole[0]), Not(ContainElement(whole[1])),
			))
			room.Store(20*65_536*4/5 - 1)
			deleteRange(ctx, far, far+1, data)
			Consistently(files(data)).Should(ContainElement(whole[0]))
			room.Store(20 * 65_536 * 4 / 5)
			deleteRange(ctx, far+1, far+2, data)
			Eventually(files(data)).ShouldNot(ContainElement(whole[0]))
			expectSamples(ctx, 0, 20*block, large.Data)
			expectSamples(ctx, far, far+5*block, small.Data[2*8:])
			Expect(errs.sent()).To(BeEmpty())
		})

		It("Should give up the segments with the most pointers once those that wait "+
			"take too much memory", func(ctx SpecContext) {
			closeDB(ctx)
			gc.Waiting = 4 * telem.Kilobyte
			open(ctx)
			// Each segment takes 32 bytes, and 36 for each of its pointers. A commit
			// beside a delete makes a pointer of its own.
			cut := slow(4 * block)
			write(ctx, 0, 1<<16, cut)
			for i := range 200 {
				deleteRange(ctx, 10*i, 10*i+1, idx, data)
			}
			whole := slow(5 * block)
			write(ctx, far, 1<<16, whole)
			seal(ctx, 2*far, telem.Float64T)
			raw := []int64{4 * 65_540, 5 * 65_540}
			Consistently(files(data)).Should(ContainElements(raw))
			closeDB(ctx)
			room.Store(math.MaxInt64)
			open(ctx)
			Eventually(files(data)).ShouldNot(ContainElement(raw[1]))
			encoded(1)
			Consistently(files(data)).Should(ContainElement(raw[0]))
			expectSamples(ctx, far, far+5*block, whole.Data)
			Expect(errs.sent()).To(BeEmpty())
		})
	})

	Describe("Off", func() {
		off := func(ctx context.Context) {
			GinkgoHelper()
			closeDB(ctx)
			extra = []cesium.Option{cesium.WithEncodingDisabled()}
			open(ctx)
		}
		on := func(ctx context.Context) {
			GinkgoHelper()
			closeDB(ctx)
			extra = nil
			open(ctx)
		}

		It("Should leave each new segment raw, and pack them once it is on again",
			func(ctx SpecContext) {
				counted := countFS{
					FS:      fs,
					counted: strconv.FormatUint(uint64(data), 10),
					reads:   &atomic.Int64{},
					creates: &atomic.Int64{},
				}
				fs = counted
				off(ctx)
				values := slow(20 * block)
				write(ctx, 0, 1<<16, values)
				seal(ctx, far, telem.Float64T)
				raw := ContainElement(int64(20 * 65_540))
				Consistently(files(data)).Should(raw)
				Expect(files(idx)()).To(raw, "the clock stays raw too")
				Expect(counted.creates.Load()).To(BeEquivalentTo(2), "no copy")
				expectSamples(ctx, 0, 20*block, values.Data)
				on(ctx)
				Eventually(files(data)).ShouldNot(raw)
				encoded(1)
				expectSamples(ctx, 0, 20*block, values.Data)
				Expect(errs.sent()).To(BeEmpty())
			})

		It("Should read packed samples, and pack what a delete leaves of them",
			func(ctx SpecContext) {
				r := rand.New(rand.NewPCG(1, 2))
				values := packedSamples(20*block, func(int) float64 {
					return float64(r.IntN(1 << 10))
				})
				write(ctx, 0, 1<<16, values)
				seal(ctx, far, telem.Float64T)
				encoded(1)
				Eventually(files(data)).Should(HaveLen(2))
				packed := largest()
				Expect(packed).To(BeNumerically("<", 20*65_540/2))
				off(ctx)
				expectSamples(ctx, 0, 20*block, values.Data)
				deleteRange(ctx, 0, 10*block, data)
				Eventually(largest).
					Should(BeNumerically("~", packed/2, 2*65_540))
				expectSamples(ctx, 10*block, 20*block, values.Data[10*block*8:])
				Expect(errs.sent()).To(BeEmpty())
			})

		It("Should free the space of a delete from a raw segment with a raw copy",
			func(ctx SpecContext) {
				off(ctx)
				values := slow(20 * block)
				write(ctx, 0, 1<<16, values)
				seal(ctx, far, telem.Float64T)
				deleteRange(ctx, 0, 10*block, data)
				Eventually(files(data)).Should(ConsistOf(
					BeEquivalentTo(10*65_540), BeNumerically("<=", 65_540),
				))
				on(ctx)
				Eventually(largest).Should(BeNumerically("<", 10*65_540/2))
				expectSamples(ctx, 10*block, 20*block, values.Data[10*block*8:])
				Expect(errs.sent()).To(BeEmpty())
			})

		It("Should give up the segments with the most pointers once those that wait "+
			"take too much memory", func(ctx SpecContext) {
			gc.Waiting = 4 * telem.Kilobyte
			off(ctx)
			// Each segment takes 32 bytes, and 36 for each of its pointers.
			cut := slow(4 * block)
			write(ctx, 0, 1<<16, cut)
			for i := range 200 {
				deleteRange(ctx, 10*i, 10*i+1, idx, data)
			}
			write(ctx, far, 1<<16, slow(5*block))
			seal(ctx, 2*far, telem.Float64T)
			on(ctx)
			encoded(1)
			Eventually(files(data)).ShouldNot(ContainElement(int64(5 * 65_540)))
			Consistently(files(data)).Should(ContainElement(int64(4 * 65_540)))
			Expect(errs.sent()).To(BeEmpty())
		})
	})

	DescribeTable("Should read faster while more bytes wait, up to the top rate, and "+
		"at its rate once none do",
		func(ctx SpecContext, rate, top, both, one, last telem.Size) {
			closeDB(ctx)
			fake := timetestutil.NewClock(time.Unix(1, 0))
			clock, gc.Rate = fake, rate
			if top != 0 {
				extra = []cesium.Option{cesium.WithMaxRewriteRate(top)}
			}
			room.Store(0)
			open(ctx)
			awaitSwitchArmed(fake)
			base := fake.Pending()
			next := func() time.Duration {
				return slices.MinFunc(fake.Deadlines(), time.Time.Compare).
					Sub(fake.Now())
			}
			// expectRead expects the next job to read size bytes at the rate want.
			expectRead := func(size int, want telem.Size) {
				GinkgoHelper()
				Eventually(fake.Pending).Should(Equal(base + 1))
				Expect(next().Seconds()).
					To(BeNumerically("~", float64(size)/float64(want), 1))
			}
			// advanceUntil lets each wait of the compactor pass until done.
			advanceUntil := func(done func() bool) {
				GinkgoHelper()
				Eventually(func() bool {
					// The compactor changes no file while it waits.
					waits, ok := fake.Pending() > base, done()
					if waits && !ok {
						fake.Advance(next())
					}
					return ok
				}).Should(BeTrue())
			}
			write(ctx, 0, 1<<16, slow(5*block))
			write(ctx, far, 2, slow(2))
			all := func() []int64 { return slices.Concat(files(idx)(), files(data)()) }
			raw := func() int { return lo.Count(all(), 5*65_540) }
			Expect(raw()).To(Equal(2))
			room.Store(math.MaxInt64)
			deleteRange(ctx, far, far+1, data)
			// The clock and the data wait, with 5 blocks each, in any order.
			expectRead(5*65_536, both)
			advanceUntil(func() bool { return raw() == 1 && len(all()) == 4 })
			advanceUntil(func() bool { return len(all()) == 5 })
			expectRead(5*65_536, one)
			advanceUntil(func() bool { return raw() == 0 && len(all()) == 4 })
			deleteRange(ctx, 0, 4*block, data)
			expectRead(65_536, last)
			Expect(errs.sent()).To(BeEmpty())
		},
		// Each 5 blocks add 320 bytes a second.
		Entry("below 4 times the rate, the default",
			telem.Size(1000), telem.Size(0),
			telem.Size(1640), telem.Size(1320), telem.Size(1000)),
		Entry("at 4 times the rate, the default",
			telem.Size(100), telem.Size(0),
			telem.Size(400), telem.Size(400), telem.Size(100)),
		Entry("at a top rate above 4 times the rate",
			telem.Size(100), telem.Size(500),
			telem.Size(500), telem.Size(420), telem.Size(100)),
		Entry("at a top rate below the rate",
			telem.Size(1000), telem.Size(300),
			telem.Size(300), telem.Size(300), telem.Size(300)),
	)
})

var _ = Describe("Check: a crash at each disk call of a pack", func() {
	It("Should open each image with every sample, and pack the segments again with no "+
		"file left over", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		im := &rewriteImages{disk: disk}
		w := &waitDB{
			disk:  disk,
			fs:    &rewriteFS{FS: disk, im: im},
			clock: timetestutil.NewClock(time.Unix(1_000_000, 0)),
			rate:  1,
		}
		w.open(ctx)
		all := []int{0}
		w.write(ctx, all...)
		w.close(ctx)
		raw := w.files()
		w.rate = unpaced
		im.expect(waitValues(all))
		w.open(ctx)
		size := func() int64 {
			var total int64
			for _, size := range segmentFiles(disk, waitData) {
				total += size
			}
			return total
		}
		// A copy waits for its turn on the clock.
		Eventually(func() int64 {
			w.clock.Advance(time.Second)
			return size()
		}).Should(BeNumerically("<", 5*65_540*4/5))
		im.expect()
		Expect(w.read(ctx)).To(Equal(waitValues(all)))
		w.close(ctx)
		im.check(ctx, func([]float64) int { return waitSegments(raw) })
	})
})
