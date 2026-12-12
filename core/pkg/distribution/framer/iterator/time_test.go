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
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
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

// readHookFS calls onRead with the directory and the size of each ReadAt on its files,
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
	return readHookFile{File: file, dir: f.dir, onRead: f.onRead}, nil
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
		TS:   DeferClose(MustSucceed(cesium.Open(ctx, "", opts...))),
	}
	StartRun(store.Run)
	return testutil.NewNode(ctx, distribution.LayerConfig{Storage: store})
}

var _ = Describe("Reduced time", func() {
	// createIndexed creates an index and a channel of each data type on it.
	createIndexed := func(
		ctx SpecContext,
		dist testutil.Node,
		dataTypes ...telem.DataType,
	) (channel.Channel, []channel.Channel) {
		GinkgoHelper()
		index := MustSucceed(dist.CreateChannels(ctx, []channel.Channel{{
			Name:     "reduced_clock",
			IsIndex:  true,
			DataType: telem.TimestampT,
		}}))[0]
		data := make([]channel.Channel, len(dataTypes))
		for i, dt := range dataTypes {
			data[i] = channel.Channel{
				Name:       "reduced_" + string(dt),
				DataType:   dt,
				LocalIndex: index.LocalKey,
			}
		}
		return index, MustSucceed(dist.CreateChannels(ctx, data))
	}
	// write writes count samples one second apart from one second to index, and count
	// samples to each channel of data.
	write := func(
		ctx SpecContext,
		dist testutil.Node,
		index channel.Channel,
		data []channel.Channel,
		count int,
	) {
		GinkgoHelper()
		keys := channel.Keys{index.Key()}
		stamps := make([]telem.TimeStamp, count)
		for i := range stamps {
			stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
		}
		series := []telem.Series{telem.NewSeries(stamps)}
		for _, ch := range data {
			keys = append(keys, ch.Key())
			if ch.DataType == telem.StringT {
				values := make([]string, count)
				for i := range values {
					values[i] = "v"
				}
				series = append(series, telem.NewSeries(values))
				continue
			}
			series = append(series, telem.MakeSeries(ch.DataType, count))
		}
		w := MustSucceed(dist.Framer.OpenWriter(ctx, writer.Config{
			Keys:           keys,
			Start:          telem.SecondTS,
			Sync:           new(true),
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewMulti(keys, series))).To(BeTrue())
		MustCommit(w)
		Expect(w.Close()).To(Succeed())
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
	// timeOf returns the series of index in fr that times s.
	timeOf := func(fr frame.Frame, index channel.Channel, s telem.Series) telem.Series {
		GinkgoHelper()
		for _, stamps := range fr.Get(index.Key()).Series {
			if stamps.AlignmentBounds() == s.AlignmentBounds() &&
				stamps.Multiple() == s.Multiple() {
				return stamps
			}
		}
		Fail("no series of the index times the series")
		return telem.Series{}
	}
	limit := telem.Reduction{Variant: telem.LimitReduction{
		Aggregation: telem.AggregationMinMax,
		PointLimit:  10,
	}}

	It("Should read about the strided stamps of a strided read from the index", func(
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
		index, data := createIndexed(ctx, dist, telem.Float32T)
		write(ctx, dist, index, data, count)
		dir := index.Key().String()
		counted.Store(&dir)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:      channel.Keys{data[0].Key()},
			Bounds:    telem.TimeRangeMax,
			Reduction: telem.Reduction{Variant: telem.StrideReduction{Factor: factor}},
		}))
		var stamps int64
		Expect(iter.SeekFirst()).To(BeTrue())
		for iter.Next(iterator.AutoSpan) {
			for _, s := range iter.Value().Get(index.Key()).Series {
				stamps += s.Len()
			}
		}
		Expect(iter.Close()).To(Succeed())
		Expect(stamps).To(Equal(int64(count / factor)))
		strided := int64(count/factor) * int64(telem.TimestampT.Density())
		Expect(read.Load()).To(BeNumerically("<", 64*strided))
	})

	It("Should give a limited read's reducible series the stamps of its alignments",
		func(ctx SpecContext) {
			dist := testutil.NewNode(ctx)
			index, data := createIndexed(ctx, dist, telem.Float32T)
			write(ctx, dist, index, data, 100)
			fr := read(ctx, dist, channel.Keys{data[0].Key()}, limit)
			values := fr.Get(data[0].Key()).Series
			Expect(values).To(HaveLen(1))
			Expect(values[0].Multiple()).To(BeNumerically(">", 1))
			expected := SeriesAt(read(ctx, dist, channel.Keys{index.Key()}, limit), 0)
			stamps := timeOf(fr, index, values[0])
			Expect(stamps).To(MatchSeriesData(expected))
			Expect(stamps.AlignmentBounds()).To(Equal(expected.AlignmentBounds()))
		},
	)

	It("Should give a string key raw stamps beside a reduced key of its index", func(
		ctx SpecContext,
	) {
		dist := testutil.NewNode(ctx)
		index, data := createIndexed(ctx, dist, telem.StringT, telem.Float32T)
		write(ctx, dist, index, data, 100)
		text, number := data[0], data[1]
		fr := read(ctx, dist, channel.Keys{text.Key(), number.Key()}, limit)
		raw := fr.Get(text.Key()).Series[0]
		Expect(raw.Multiple()).To(Equal(uint32(1)))
		Expect(raw.Len()).To(Equal(int64(100)))
		rawStamps := timeOf(fr, index, raw)
		Expect(rawStamps.Len()).To(Equal(int64(100)))
		Expect(rawStamps.ValueAt[telem.TimeStamp](0)).To(Equal(telem.SecondTS))
		Expect(rawStamps.ValueAt[telem.TimeStamp](-1)).To(Equal(100 * telem.SecondTS))
		reduced := fr.Get(number.Key()).Series[0]
		Expect(reduced.Multiple()).To(BeNumerically(">", 1))
		expected := SeriesAt(read(ctx, dist, channel.Keys{index.Key()}, limit), 0)
		Expect(timeOf(fr, index, reduced)).To(MatchSeriesData(expected))
	})

	It("Should send only the reduced samples of a requested index beside a raw key "+
		"that it times", func(ctx SpecContext) {
		dist := testutil.NewNode(ctx)
		index, data := createIndexed(ctx, dist, telem.StringT, telem.Float32T)
		write(ctx, dist, index, data, 100)
		text, number := data[0], data[1]
		keys := channel.Keys{index.Key(), text.Key(), number.Key()}
		fr := read(ctx, dist, keys, limit)
		Expect(fr.Get(text.Key()).Series[0].Len()).To(Equal(int64(100)))
		stamps := fr.Get(index.Key()).Series
		Expect(stamps).To(HaveLen(1))
		expected := SeriesAt(read(ctx, dist, channel.Keys{index.Key()}, limit), 0)
		Expect(stamps[0]).To(MatchSeriesData(expected))
		Expect(stamps[0].AlignmentBounds()).To(Equal(expected.AlignmentBounds()))
		Expect(stamps[0].Multiple()).To(Equal(expected.Multiple()))
	})

	It("Should keep the group size of a limited read's time across a seek", func(
		ctx SpecContext,
	) {
		dist := testutil.NewNode(ctx)
		index, data := createIndexed(ctx, dist, telem.Float32T)
		write(ctx, dist, index, data, 100)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:      channel.Keys{data[0].Key()},
			Bounds:    telem.TimeRangeMax,
			Reduction: limit,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
		// The read keeps the group size of its first read, so the time must too, even
		// when more samples would give a new count a different one.
		keys := channel.Keys{index.Key(), data[0].Key()}
		stamps := make([]telem.TimeStamp, 100)
		for i := range stamps {
			stamps[i] = telem.TimeStamp(101+i) * telem.SecondTS
		}
		w := MustSucceed(dist.Framer.OpenWriter(ctx, writer.Config{
			Keys:           keys,
			Start:          101 * telem.SecondTS,
			Sync:           new(true),
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.MakeSeries(telem.Float32T, len(stamps)),
		}))).To(BeTrue())
		MustCommit(w)
		Expect(w.Close()).To(Succeed())
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		values := fr.Get(data[0].Key()).Series
		Expect(values).ToNot(BeEmpty())
		for _, v := range values {
			timeOf(fr, index, v)
		}
	})

	It("Should read the time of a limited read from the bounds it moves to", func(
		ctx SpecContext,
	) {
		dist := testutil.NewNode(ctx)
		index, data := createIndexed(ctx, dist, telem.StringT, telem.Float32T)
		write(ctx, dist, index, data, 100)
		text, number := data[0], data[1]
		moved := (51 * telem.SecondTS).Range(101 * telem.SecondTS)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:      channel.Keys{text.Key(), number.Key()},
			Bounds:    telem.SecondTS.Range(51 * telem.SecondTS),
			Reduction: limit,
		}))
		Expect(iter.SetBounds(moved)).To(BeTrue())
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		raw := fr.Get(text.Key()).Series[0]
		Expect(raw.Len()).To(Equal(int64(50)))
		rawStamps := timeOf(fr, index, raw)
		Expect(rawStamps.ValueAt[telem.TimeStamp](0)).To(Equal(51 * telem.SecondTS))
		Expect(rawStamps.ValueAt[telem.TimeStamp](-1)).To(Equal(100 * telem.SecondTS))
		indexIter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:      channel.Keys{index.Key()},
			Bounds:    moved,
			Reduction: limit,
		}))
		Expect(indexIter.SeekFirst()).To(BeTrue())
		Expect(indexIter.Next(telem.TimeSpanMax)).To(BeTrue())
		expected := SeriesAt(indexIter.Value(), 0)
		Expect(indexIter.Close()).To(Succeed())
		reduced := fr.Get(number.Key()).Series[0]
		Expect(timeOf(fr, index, reduced)).To(MatchSeriesData(expected))
	})
})

var _ = Describe("Time of clocks at different rates", func() {
	// clocked creates an index and a data channel on it, and writes count samples of
	// each, step apart from one second.
	clocked := func(
		ctx SpecContext,
		dist testutil.Node,
		name string,
		count int,
		step telem.TimeSpan,
	) (channel.Channel, channel.Channel) {
		GinkgoHelper()
		index := MustSucceed(dist.CreateChannels(ctx, []channel.Channel{{
			Name:     name + "_time",
			IsIndex:  true,
			DataType: telem.TimestampT,
		}}))[0]
		data := MustSucceed(dist.CreateChannels(ctx, []channel.Channel{{
			Name:       name,
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}}))[0]
		stamps := make([]telem.TimeStamp, count)
		for i := range stamps {
			stamps[i] = telem.SecondTS.Add(telem.TimeSpan(i) * step)
		}
		keys := channel.Keys{index.Key(), data.Key()}
		w := MustSucceed(dist.Framer.OpenWriter(ctx, writer.Config{
			Keys:           keys,
			Start:          telem.SecondTS,
			Sync:           new(true),
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.MakeSeries(telem.Float32T, count),
		}))).To(BeTrue())
		MustCommit(w)
		Expect(w.Close()).To(Succeed())
		return index, data
	}

	// openFaulty opens a node that fails the time reads of the clock failing names.
	openFaulty := func(ctx SpecContext) (testutil.Node, *atomic.Pointer[string]) {
		GinkgoHelper()
		failing := &atomic.Pointer[string]{}
		dist := openStored(ctx, cesium.WithFS(readHookFS{
			FS: xfs.NewMem(),
			onRead: func(dir string, n int) error {
				// The data read looks up single stamps of the index, and the time read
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
		slowIndex, slow := clocked(ctx, dist, "slow", 10, telem.Second)
		_, fast := clocked(ctx, dist, "fast", 1000, 10*telem.Millisecond)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:      channel.Keys{slow.Key(), fast.Key()},
			Bounds:    telem.TimeRangeMax,
			ChunkSize: 10,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		Expect(fr.Get(slow.Key()).Len()).To(Equal(int64(10)))
		Expect(fr.Get(slowIndex.Key()).Len()).To(Equal(int64(10)))
	})

	It("Should join the stamps of a series that spans more than one chunk of its clock",
		func(ctx SpecContext) {
			dist := openStored(
				ctx,
				cesium.WithFS(xfs.NewMem()),
				cesium.WithChunkSize(64),
			)
			index, data := clocked(ctx, dist, "long", 100, telem.Second)
			iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
				Keys:      channel.Keys{data.Key()},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 100,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
			fr := iter.Value()
			Expect(iter.Close()).To(Succeed())
			values := fr.Get(data.Key()).Series
			Expect(values).To(HaveLen(1))
			Expect(values[0].Len()).To(Equal(int64(100)))
			stamps := fr.Get(index.Key()).Series
			Expect(stamps).To(HaveLen(1))
			Expect(stamps[0].AlignmentBounds()).To(Equal(values[0].AlignmentBounds()))
			Expect(stamps[0].ValueAt[telem.TimeStamp](0)).To(Equal(telem.SecondTS))
			Expect(
				stamps[0].ValueAt[telem.TimeStamp](-1),
			).To(Equal(100 * telem.SecondTS))
		},
	)

	It("Should time every series of a slow and a fast clock at the default chunk size",
		func(ctx SpecContext) {
			dist := openStored(ctx, cesium.WithFS(xfs.NewMem()))
			slowIndex, slow := clocked(ctx, dist, "slow", 2_000, telem.Second)
			fastIndex, fast := clocked(ctx, dist, "fast", 100_000, 20*telem.Millisecond)
			iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
				Keys:   channel.Keys{slow.Key(), fast.Key()},
				Bounds: telem.TimeRangeMax,
			}))
			timed := map[channel.Key]int64{}
			Expect(iter.SeekFirst()).To(BeTrue())
			for iter.Next(iterator.AutoSpan) {
				fr := iter.Value()
				for _, pair := range [][2]channel.Channel{
					{slow, slowIndex},
					{fast, fastIndex},
				} {
					for _, s := range fr.Get(pair[0].Key()).Series {
						Expect(fr.Get(pair[1].Key()).Series).To(ContainElement(
							WithTransform(
								telem.Series.AlignmentBounds,
								Equal(s.AlignmentBounds()),
							),
						))
						timed[pair[0].Key()] += s.Len()
					}
				}
			}
			Expect(iter.Close()).To(Succeed())
			Expect(timed).To(Equal(map[channel.Key]int64{
				slow.Key(): 2_000,
				fast.Key(): 100_000,
			}))
		},
	)

	It("Should return a failed time read from Error and Close as an error of the data "+
		"channel that holds the error of its clock", func(ctx SpecContext) {
		dist, failing := openFaulty(ctx)
		index, data := clocked(ctx, dist, "failing", 10, telem.Second)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   channel.Keys{data.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		dir := index.Key().String()
		failing.Store(&dir)
		Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
		Expect(iter.Next(iterator.AutoSpan)).To(BeFalse())
		err := iter.Error()
		dataErr := MustBeOk(errors.AsType[cesium.ChannelError](err))
		Expect(dataErr.Key).To(Equal(uint32(data.Key())))
		clockErr := MustBeOk(errors.AsType[cesium.ChannelError](dataErr.Err))
		Expect(clockErr.Key).To(Equal(uint32(index.Key())))
		Expect(clockErr.Err).To(MatchError(ErrFault))
		Expect(iter.Close()).To(MatchError(err))
	})

	It("Should keep the error of a failed time read until a seek or SetBounds", func(
		ctx SpecContext,
	) {
		dist, failing := openFaulty(ctx)
		index, data := clocked(ctx, dist, "kept", 20, telem.Second)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   channel.Keys{data.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		dir := index.Key().String()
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
		Expect(iter.Value().Get(index.Key()).Len()).To(Equal(int64(5)))
		failRead(iter.Next)
		Expect(iter.SetBounds(telem.TimeRangeMax)).To(BeTrue())
		Expect(iter.Error()).To(Succeed())
		Expect(iter.Close()).To(Succeed())
	})

	It("Should clear the error of a failed time read on a seek", func(ctx SpecContext) {
		dist, failing := openFaulty(ctx)
		index, data := clocked(ctx, dist, "cleared", 10, telem.Second)
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   channel.Keys{data.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		dir := index.Key().String()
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
		index, data channel.Channel
		// The next read of the directory that holding names waits until resume runs.
		holding       *atomic.Pointer[string]
		held, resumed chan struct{}
		resume        func()
	)
	// write writes stamps to index and values to data in one commit.
	write := func(ctx SpecContext, stamps, values telem.Series) {
		GinkgoHelper()
		keys := channel.Keys{index.Key(), data.Key()}
		w := MustSucceed(dist.Framer.OpenWriter(ctx, writer.Config{
			Keys:           keys,
			Start:          stamps.ValueAt[telem.TimeStamp](0),
			Sync:           new(true),
			ControlSubject: testSubject,
		}))
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{stamps, values}))).
			To(BeTrue())
		MustCommit(w)
		Expect(w.Close()).To(Succeed())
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
		index = MustSucceed(dist.CreateChannels(ctx, []channel.Channel{{
			Name:     "moved_time",
			IsIndex:  true,
			DataType: telem.TimestampT,
		}}))[0]
		data = MustSucceed(dist.CreateChannels(ctx, []channel.Channel{{
			Name:       "moved",
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}}))[0]
		write(
			ctx,
			telem.NewSeriesSecondsTSV(10, 11, 12),
			telem.NewSeriesV[float32](1, 2, 3),
		)
	})

	It("Should time a series after a write adds an earlier domain to its clock", func(
		ctx SpecContext,
	) {
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   channel.Keys{data.Key()},
			Bounds: telem.TimeRangeMax,
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		dir := data.Key().String()
		holding.Store(&dir)
		next := make(chan bool, 1)
		go func() { next <- iter.Next(iterator.AutoSpan) }()
		Eventually(held).Should(BeClosed())
		write(ctx, telem.NewSeriesSecondsTSV(5, 6), telem.NewSeriesV[float32](4, 5))
		resume()
		var ok bool
		Eventually(next).Should(Receive(&ok))
		Expect(iter.Error()).To(Succeed())
		Expect(ok).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		Expect(fr.Get(data.Key()).Series).To(HaveLen(1))
		Expect(fr.Get(index.Key()).Series).To(HaveLen(1))
		Expect(fr.Get(index.Key()).Series[0]).
			To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12)))
		Expect(fr.Get(index.Key()).Series[0].AlignmentBounds()).
			To(Equal(fr.Get(data.Key()).Series[0].AlignmentBounds()))
	})

	It("Should send a requested index once when a write adds an earlier domain "+
		"between the seek and the read", func(ctx SpecContext) {
		iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
			Keys:   channel.Keys{data.Key(), index.Key()},
			Bounds: (10 * telem.SecondTS).Range(20 * telem.SecondTS),
		}))
		Expect(iter.SeekFirst()).To(BeTrue())
		write(ctx, telem.NewSeriesSecondsTSV(5, 6), telem.NewSeriesV[float32](4, 5))
		Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
		fr := iter.Value()
		Expect(iter.Close()).To(Succeed())
		Expect(fr.Get(data.Key()).Series).To(HaveLen(1))
		Expect(fr.Get(index.Key()).Series).To(HaveLen(1))
		Expect(fr.Get(index.Key()).Series[0]).
			To(MatchSeriesData(telem.NewSeriesSecondsTSV(10, 11, 12)))
	})

	It("Should fail the read of a series whose stamps a delete removes during the "+
		"read with an error of the data channel that holds an error of its clock",
		func(ctx SpecContext) {
			iter := MustSucceed(dist.Framer.OpenIterator(ctx, iterator.Config{
				Keys:   channel.Keys{data.Key()},
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekFirst()).To(BeTrue())
			dir := data.Key().String()
			holding.Store(&dir)
			next := make(chan bool, 1)
			go func() { next <- iter.Next(iterator.AutoSpan) }()
			Eventually(held).Should(BeClosed())
			Expect(dist.Framer.DeleteTimeRange(
				ctx,
				channel.Keys{data.Key(), index.Key()},
				telem.TimeRangeMax,
			)).To(Succeed())
			resume()
			Eventually(next).Should(Receive(BeFalse()))
			Expect(iter.Error()).To(MatchError(fmt.Sprintf(
				"channel <%d>: channel <%d>: has no stamps for the samples in %s",
				data.Key(),
				index.Key(),
				(10 * telem.SecondTS).Range(12*telem.SecondTS+1),
			)))
			err := iter.Error()
			dataErr := MustBeOk(errors.AsType[cesium.ChannelError](err))
			Expect(dataErr.Key).To(Equal(uint32(data.Key())))
			clockErr := MustBeOk(errors.AsType[cesium.ChannelError](dataErr.Err))
			Expect(clockErr.Key).To(Equal(uint32(index.Key())))
			Expect(iter.Close()).To(MatchError(err))
		})
})
