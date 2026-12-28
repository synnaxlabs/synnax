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
	"path"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// readHookFS calls onRead with the directory of the file and the size of each ReadAt,
// and fails the read with the error that onRead returns.
type readHookFS struct {
	xfs.FS
	dir    string
	onRead func(dir string, n int) error
}

// Sub implements xfs.FS.
func (f readHookFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return readHookFS{FS: sub, dir: path.Join(f.dir, name), onRead: f.onRead}, nil
}

// Open implements xfs.FS.
func (f readHookFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return readHookFile{
		File:   file,
		dir:    path.Dir(path.Join(f.dir, name)),
		onRead: f.onRead,
	}, nil
}

type readHookFile struct {
	xfs.File
	dir    string
	onRead func(dir string, n int) error
}

// ReadAt implements xfs.File.
func (f readHookFile) ReadAt(p []byte, off int64) (int, error) {
	if err := f.onRead(f.dir, len(p)); err != nil {
		return 0, err
	}
	return f.File.ReadAt(p, off)
}

// openStored opens a node on in-memory storage whose Cesium opens with opts.
func openStored(ctx SpecContext, opts ...cesium.Option) testutil.Node {
	GinkgoHelper()
	kv := DeferClose(memkv.New())
	store := &storage.Layer{
		KV:   kv,
		Gorp: gorp.Wrap(kv),
		TS: DeferCloseContext(
			MustSucceed(cesium.Open(
				ctx,
				"",
				append(opts, cesium.WithClockKeys(newClockKeys))...,
			)),
		),
	}
	store.TS.SetRecordedClocks(nil)
	StartRun(store.Run)
	return testutil.NewNode(ctx, distribution.LayerConfig{Storage: store})
}

var _ = Describe("Reduced time", func() {
	// create creates a channel of each data type.
	create := func(
		ctx SpecContext,
		dist testutil.Node,
		dataTypes ...telem.DataType,
	) channel.Keys {
		GinkgoHelper()
		data := make([]channel.Channel, len(dataTypes))
		for i, dt := range dataTypes {
			data[i] = channel.Channel{Name: "reduced_" + string(dt), DataType: dt}
		}
		return testutil.ChannelKeys(MustSucceed(dist.CreateChannels(ctx, data)))
	}
	// stampsFrom returns count stamps one second apart from second.
	stampsFrom := func(second, count int) telem.Series {
		stamps := make([]telem.TimeStamp, count)
		for i := range stamps {
			stamps[i] = telem.TimeStamp(second+i) * telem.SecondTS
		}
		return telem.NewSeries(stamps)
	}
	// write writes count samples one second apart from one second to a float32 channel,
	// and returns its clock.
	write := func(
		ctx SpecContext,
		dist testutil.Node,
		key channel.Key,
		count int,
	) channel.Key {
		GinkgoHelper()
		return writeClocked(
			ctx,
			dist,
			channel.Keys{key},
			stampsFrom(1, count),
			telem.MakeSeries(telem.Float32T, count),
		)
	}
	// writeBoth writes 100 samples one second apart from one second to text and number.
	writeBoth := func(ctx SpecContext, dist testutil.Node, text, number channel.Key) {
		GinkgoHelper()
		values := make([]string, 100)
		for i := range values {
			values[i] = "v"
		}
		writeClocked(
			ctx,
			dist,
			channel.Keys{text, number},
			stampsFrom(1, 100),
			telem.NewSeries(values),
			telem.MakeSeries(telem.Float32T, 100),
		)
	}
	// read returns the frame of one read of keys over all time with reduction.
	read := func(
		ctx SpecContext,
		dist testutil.Node,
		keys channel.Keys,
		reduction telem.Reduction,
	) frame.Frame {
		GinkgoHelper()
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:      keys,
			Bounds:    telem.TimeRangeMax,
			Reduction: reduction,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		return fr
	}
	limit := telem.Reduction{Variant: telem.LimitReduction{
		Aggregation: telem.AggregationMinMax,
		PointLimit:  10,
	}}

	It("Should read about the strided stamps of a strided read from the clock", func(
		ctx SpecContext,
	) {
		const (
			count  = 200_000
			factor = 10_000
		)
		counted := &atomic.Pointer[string]{}
		read := &atomic.Int64{}
		dist := openStored(ctx, cesium.WithFS(readHookFS{
			FS: xfs.NewMem(),
			onRead: func(dir string, n int) error {
				if c := counted.Load(); c != nil && *c == dir {
					read.Add(int64(n))
				}
				return nil
			},
		}))
		key := create(ctx, dist, telem.Float32T)[0]
		clock := write(ctx, dist, key, count)
		dir := clock.String()
		counted.Store(&dir)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:      channel.Keys{key},
			Bounds:    telem.TimeRangeMax,
			Reduction: telem.Reduction{Variant: telem.StrideReduction{Factor: factor}},
		}))
		var stamps int64
		Expect(iter.SeekFirst()).To(BeTrue())
		for iter.Next(iterator.AutoSpan) {
			for _, s := range iter.Value().Get(clock).Series {
				stamps += s.Len()
			}
		}
		Expect(iter.Close()).To(Succeed())
		Expect(stamps).To(Equal(int64(count / factor)))
		strided := int64(count/factor) * int64(telem.TimestampT.Density())
		Expect(read.Load()).To(BeNumerically(">", 0))
		Expect(read.Load()).To(BeNumerically("<", 64*strided))
	})

	DescribeTable("Should give a limited read the stamps of its reduced points",
		func(ctx SpecContext, aggregation telem.Aggregation, seconds []int64) {
			dist := testutil.NewNode(ctx)
			key := create(ctx, dist, telem.Float32T)[0]
			write(ctx, dist, key, 100)
			fr := read(ctx, dist, channel.Keys{key}, telem.Reduction{
				Variant: telem.LimitReduction{Aggregation: aggregation, PointLimit: 10},
			})
			values := fr.Get(key).Series
			Expect(values).To(HaveLen(1))
			Expect(values[0].Multiple()).To(Equal(uint32(10)))
			Expect(timeOf(fr, values[0])).To(MatchSeriesData(secondStamps(seconds...)))
		},
		Entry(
			"of the least and the greatest samples",
			telem.AggregationMinMax,
			[]int64{1, 20, 21, 40, 41, 60, 61, 80, 81, 100},
		),
		Entry(
			"of a decimation",
			telem.AggregationDecimate,
			[]int64{1, 11, 21, 31, 41, 51, 61, 71, 81, 91},
		),
	)

	It("Should give a string key raw stamps beside a reduced key of its clock", func(
		ctx SpecContext,
	) {
		dist := testutil.NewNode(ctx)
		keys := create(ctx, dist, telem.StringT, telem.Float32T)
		text, number := keys[0], keys[1]
		writeBoth(ctx, dist, text, number)
		fr := read(ctx, dist, keys, limit)
		raw := fr.Get(text).Series[0]
		Expect(raw.Multiple()).To(Equal(uint32(1)))
		Expect(raw.Len()).To(Equal(int64(100)))
		Expect(timeOf(fr, raw)).To(MatchSeriesData(stampsFrom(1, 100)))
		reduced := fr.Get(number).Series[0]
		Expect(reduced.Clock).To(Equal(raw.Clock))
		Expect(reduced.Multiple()).To(Equal(uint32(10)))
		Expect(timeOf(fr, reduced)).To(MatchSeriesData(
			secondStamps(1, 20, 21, 40, 41, 60, 61, 80, 81, 100),
		))
	})

	It("Should keep the group size of a limited read's time across a seek", func(
		ctx SpecContext,
	) {
		dist := testutil.NewNode(ctx)
		key := create(ctx, dist, telem.Float32T)[0]
		write(ctx, dist, key, 100)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:      channel.Keys{key},
			Bounds:    telem.TimeRangeMax,
			Reduction: limit,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
		multiple := iter.Value().Get(key).Series[0].Multiple()
		// The read keeps the group size of its first read, so the time must too, even
		// when more samples would give a new count a different one.
		writeClocked(
			ctx,
			dist,
			channel.Keys{key},
			stampsFrom(101, 100),
			telem.MakeSeries(telem.Float32T, 100),
		)
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		values := fr.Get(key).Series
		Expect(values).ToNot(BeEmpty())
		var points int64
		for _, v := range values {
			Expect(v.Multiple()).To(Equal(multiple))
			points += timeOf(fr, v).Len()
		}
		Expect(points).To(Equal(int64(20)))
	})

	It("Should read the time of a limited read from the bounds it moves to", func(
		ctx SpecContext,
	) {
		dist := testutil.NewNode(ctx)
		keys := create(ctx, dist, telem.StringT, telem.Float32T)
		text, number := keys[0], keys[1]
		writeBoth(ctx, dist, text, number)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:      keys,
			Bounds:    telem.SecondTS.Range(51 * telem.SecondTS),
			Reduction: limit,
		}))
		Expect(iter.SetBounds(
			(51 * telem.SecondTS).Range(101 * telem.SecondTS),
		)).To(BeTrue())
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		raw := fr.Get(text).Series[0]
		Expect(raw.Len()).To(Equal(int64(50)))
		Expect(timeOf(fr, raw)).To(MatchSeriesData(stampsFrom(51, 50)))
		Expect(timeOf(fr, fr.Get(number).Series[0])).To(MatchSeriesData(
			secondStamps(51, 60, 61, 70, 71, 80, 81, 90, 91, 100),
		))
	})
})

var _ = Describe("Time of clocks at different rates", func() {
	// clocked creates a channel, writes count samples to it, step apart from one
	// second, and returns the clock and the channel.
	clocked := func(
		ctx SpecContext,
		dist testutil.Node,
		name string,
		count int,
		step telem.TimeSpan,
	) (clock, data channel.Key) {
		GinkgoHelper()
		data = MustSucceed(dist.CreateChannels(ctx, []channel.Channel{{
			Name:     name,
			DataType: telem.Float32T,
		}}))[0].Key()
		stamps := make([]telem.TimeStamp, count)
		for i := range stamps {
			stamps[i] = telem.SecondTS.Add(telem.TimeSpan(i) * step)
		}
		return writeClocked(
			ctx,
			dist,
			channel.Keys{data},
			telem.NewSeries(stamps),
			telem.MakeSeries(telem.Float32T, count),
		), data
	}

	// openFaulty opens a node that fails the time reads of the clock failing names.
	openFaulty := func(ctx SpecContext) (testutil.Node, *atomic.Pointer[string]) {
		GinkgoHelper()
		failing := &atomic.Pointer[string]{}
		dist := openStored(ctx, cesium.WithFS(readHookFS{
			FS: xfs.NewMem(),
			onRead: func(dir string, n int) error {
				// The data read looks up single stamps of the clock, and the time read
				// reads them in bulk, so only the time read fails.
				if d := failing.Load(); d != nil && *d == dir &&
					n > int(telem.TimestampT.Density()) {
					return ErrFault
				}
				return nil
			},
		}))
		return dist, failing
	}

	It("Should read the time of a slow clock's series beside a fast clock", func(
		ctx SpecContext,
	) {
		dist := openStored(ctx, cesium.WithFS(xfs.NewMem()), cesium.WithChunkSize(64))
		slowClock, slow := clocked(ctx, dist, "slow", 10, telem.Second)
		_, fast := clocked(ctx, dist, "fast", 1000, 10*telem.Millisecond)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:      channel.Keys{slow, fast},
			Bounds:    telem.TimeRangeMax,
			ChunkSize: 10,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		Expect(fr.Get(slow).Len()).To(Equal(int64(10)))
		Expect(fr.Get(slowClock).Len()).To(Equal(int64(10)))
	})

	It("Should give each chunk of a series that takes more than one its stamps", func(
		ctx SpecContext,
	) {
		dist := openStored(ctx, cesium.WithFS(xfs.NewMem()), cesium.WithChunkSize(64))
		clock, data := clocked(ctx, dist, "long", 100, telem.Second)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:      channel.Keys{data},
			Bounds:    telem.TimeRangeMax,
			ChunkSize: 100,
		}))
		var (
			lengths []int64
			read    []telem.TimeStamp
		)
		Expect(iter.SeekFirst()).To(BeTrue())
		for iter.Next(iterator.AutoSpan) {
			fr := iter.Value()
			values, stamps := fr.Get(data).Series, fr.Get(clock).Series
			Expect(values).To(HaveLen(1))
			Expect(stamps).To(HaveLen(1))
			Expect(stamps[0].AlignmentBounds()).To(Equal(values[0].AlignmentBounds()))
			lengths = append(lengths, values[0].Len())
			read = append(read, stamps[0].Unmarshal[telem.TimeStamp]()...)
		}
		Expect(iter.Close()).To(Succeed())
		Expect(lengths).To(Equal([]int64{64, 36}))
		Expect(read).To(HaveLen(100))
		Expect(read[0]).To(Equal(telem.SecondTS))
		Expect(read[99]).To(Equal(100 * telem.SecondTS))
	})

	It("Should time every series of a slow and a fast clock at the default chunk size",
		func(ctx SpecContext) {
			dist := openStored(ctx, cesium.WithFS(xfs.NewMem()))
			slowClock, slow := clocked(ctx, dist, "slow", 2_000, telem.Second)
			fastClock, fast := clocked(ctx, dist, "fast", 100_000, 20*telem.Millisecond)
			iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
				Keys:   channel.Keys{slow, fast},
				Bounds: telem.TimeRangeMax,
			}))
			timed := map[channel.Key]int64{}
			Expect(iter.SeekFirst()).To(BeTrue())
			for iter.Next(iterator.AutoSpan) {
				fr := iter.Value()
				for _, pair := range [][2]channel.Key{
					{slow, slowClock},
					{fast, fastClock},
				} {
					for _, s := range fr.Get(pair[0]).Series {
						Expect(fr.Get(pair[1]).Series).To(ContainElement(
							WithTransform(
								telem.Series.AlignmentBounds,
								Equal(s.AlignmentBounds()),
							),
						))
						timed[pair[0]] += s.Len()
					}
				}
			}
			Expect(iter.Close()).To(Succeed())
			Expect(timed).To(Equal(map[channel.Key]int64{
				slow: 2_000,
				fast: 100_000,
			}))
		},
	)

	It("Should return a failed time read from Error and Close as an error of the data "+
		"channel that holds the error of its clock", func(ctx SpecContext) {
		dist, failing := openFaulty(ctx)
		clock, data := clocked(ctx, dist, "failing", 10, telem.Second)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   channel.Keys{data},
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		dir := clock.String()
		failing.Store(&dir)
		Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
		Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
		err := iter.Error()
		dataErr := MustBeOK(errors.AsType[cesium.ChannelError](err))
		Expect(dataErr.Key).To(Equal(uint32(data)))
		clockErr := MustBeOK(errors.AsType[cesium.ChannelError](dataErr.Err))
		Expect(clockErr.Key).To(Equal(uint32(clock)))
		Expect(clockErr.Err).To(MatchError(ErrFault))
		Expect(iter.Close()).To(MatchError(err))
	})

	It("Should keep the error of a failed time read until a seek or SetBounds", func(
		ctx SpecContext,
	) {
		dist, failing := openFaulty(ctx)
		clock, data := clocked(ctx, dist, "kept", 20, telem.Second)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   channel.Keys{data},
			Bounds: telem.TimeRangeMax,
		}))
		dir := clock.String()
		// failRead runs read while the time read fails, then clears the fault.
		failRead := func(read func(telem.TimeSpan) bool) {
			GinkgoHelper()
			failing.Store(&dir)
			Expect(read(5 * telem.Second)).To(BeFalse())
			failing.Store(nil)
		}
		Expect(iter.SeekFirst()).To(BeTrue())
		failRead(iter.Next)
		Expect(iter.Next(5 * telem.Second)).To(BeFalse())
		Expect(iter.SeekLast()).To(BeTrue())
		failRead(iter.Prev)
		Expect(iter.Prev(5 * telem.Second)).To(BeFalse())
		Expect(iter.Error()).To(MatchError(ErrFault))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Error()).To(Succeed())
		Expect(iter.Next(5 * telem.Second)).To(BeTrue())
		Expect(iter.Value().Get(clock).Len()).To(Equal(int64(5)))
		failRead(iter.Next)
		Expect(iter.SetBounds(telem.TimeRangeMax)).To(BeTrue())
		Expect(iter.Error()).To(Succeed())
		Expect(iter.Close()).To(Succeed())
	})

	It("Should clear the error of a failed time read on a seek", func(ctx SpecContext) {
		dist, failing := openFaulty(ctx)
		clock, data := clocked(ctx, dist, "cleared", 10, telem.Second)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   channel.Keys{data},
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		dir := clock.String()
		failing.Store(&dir)
		Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
		failing.Store(nil)
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Close()).To(Succeed())
	})
})

var _ = Describe("Time of a clock that a write changes during the read", func() {
	var (
		dist        testutil.Node
		clock, data channel.Key
		// The next read of the directory that holding names waits until resume runs.
		holding       *atomic.Pointer[string]
		held, resumed chan struct{}
		resume        func()
	)
	// write writes values to data at stamps in one commit, and returns the clock.
	write := func(ctx SpecContext, stamps, values telem.Series) channel.Key {
		GinkgoHelper()
		return writeClocked(ctx, dist, channel.Keys{data}, stamps, values)
	}
	BeforeEach(func(ctx SpecContext) {
		holding = &atomic.Pointer[string]{}
		held, resumed = make(chan struct{}), make(chan struct{})
		resume = sync.OnceFunc(func() { close(resumed) })
		dist = openStored(ctx, cesium.WithFS(readHookFS{
			FS: xfs.NewMem(),
			onRead: func(dir string, _ int) error {
				if d := holding.Load(); d != nil && *d == dir &&
					holding.CompareAndSwap(d, nil) {
					close(held)
					<-resumed
				}
				return nil
			},
		}))
		DeferCleanup(resume)
		data = MustSucceed(dist.CreateChannels(ctx, []channel.Channel{{
			Name:     "moved",
			DataType: telem.Float32T,
		}}))[0].Key()
		clock = write(
			ctx,
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeriesV[float32](1, 2, 3),
		)
	})

	It("Should time a series after a write of earlier samples on another clock", func(
		ctx SpecContext,
	) {
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   channel.Keys{data},
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		dir := data.String()
		holding.Store(&dir)
		next := make(chan bool, 1)
		go func() { next <- iter.Next(iterator.AutoSpan) }()
		Eventually(held).Should(BeClosed())
		Expect(write(
			ctx,
			telem.NewSeriesSecondsTSV(5, 6),
			telem.NewSeriesV[float32](4, 5),
		)).ToNot(Equal(clock))
		resume()
		var ok bool
		Eventually(next).Should(Receive(&ok))
		Expect(iter.Error()).To(Succeed())
		Expect(ok).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		Expect(fr.Get(data).Series).To(HaveLen(1))
		Expect(fr.Get(clock).Series).To(HaveLen(1))
		Expect(fr.Get(clock).Series[0]).
			To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12)))
		Expect(fr.Get(clock).Series[0].AlignmentBounds()).
			To(Equal(fr.Get(data).Series[0].AlignmentBounds()))
	})

	It("Should give the stamps of the samples that a read loaded before a delete "+
		"removed them during the read",
		func(ctx SpecContext) {
			iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
				Keys:   channel.Keys{data},
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			dir := data.String()
			holding.Store(&dir)
			next := make(chan bool, 1)
			go func() { next <- iter.Next(iterator.AutoSpan) }()
			Eventually(held).Should(BeClosed())
			Expect(dist.Framer.DeleteTimeRange(
				ctx,
				channel.Keys{data},
				telem.TimeRangeMax,
			)).To(Succeed())
			resume()
			var ok bool
			Eventually(next).Should(Receive(&ok))
			Expect(iter.Error()).To(Succeed())
			Expect(ok).To(BeTrue())
			fr := iter.Value()
			Expect(iter.Close()).To(Succeed())
			Expect(fr.Get(data).Series).To(HaveLen(1))
			Expect(fr.Get(data).Series[0]).
				To(MatchSeriesData(telem.NewSeriesV[float32](1, 2, 3)))
			Expect(fr.Get(clock).Series).To(HaveLen(1))
			Expect(fr.Get(clock).Series[0]).
				To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12)))
		})
})
