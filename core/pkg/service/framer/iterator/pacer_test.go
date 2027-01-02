// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// secs returns the stamp of s seconds.
func secs(
	s float64,
) telem.TimeStamp {
	return telem.TimeStamp(s * float64(telem.Second))
}

// stampsAt returns the stamps of seconds.
func stampsAt(seconds ...float64) []telem.TimeStamp {
	out := make([]telem.TimeStamp, len(seconds))
	for i, s := range seconds {
		out[i] = secs(s)
	}
	return out
}

// span returns the seconds from first to last, one apart.
func span(first, last float64) []float64 {
	var out []float64
	for s := first; s <= last; s++ {
		out = append(out, s)
	}
	return out
}

// overwrite puts the stamps to in the place of the stamps from in the files of clock.
func overwrite(disk fs.FS, clock channel.Key, from, to []telem.TimeStamp) {
	GinkgoHelper()
	dir := MustSucceed(disk.Sub("cesium/" + clock.String()))
	found := 0
	for _, info := range MustSucceed(dir.List("")) {
		at := bytes.Index(
			MustSucceed(fs.ReadFile(dir, info.Name())),
			telem.NewSeries(from).Data,
		)
		if at < 0 {
			continue
		}
		found++
		file := MustSucceed(dir.Open(info.Name(), os.O_RDWR))
		MustSucceed(file.WriteAt(telem.NewSeries(to).Data, int64(at)))
		Expect(file.Close()).To(Succeed())
	}
	Expect(found).To(Equal(1))
}

var _ = Describe("Pacer", Ordered, func() {
	var (
		node        testutil.Node
		iteratorSvc *iterator.Service
		channelSvc  *channel.Service
		creator     calctestutil.Creator
		// disk holds the stored samples of node.
		disk fs.FS
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		disk = fs.NewMem()
		store := DeferClose(storagetestutil.OpenLayer(
			GinkgoT().Context(),
			storage.LayerConfig{TSFS: disk, ClockKeys: newClockKeys()},
		))
		node = testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
		var calcSvc *calculation.Service
		iteratorSvc, channelSvc, calcSvc = openServices(ctx, node)
		creator = calctestutil.Creator{
			DB:          node.DB,
			Channel:     channelSvc,
			Calculation: calcSvc,
		}
	})

	// samplesOf returns value(s) for each of seconds.
	samplesOf := func(seconds []float64, value func(float64) float32) telem.Series {
		samples := make([]float32, len(seconds))
		for i, s := range seconds {
			samples[i] = value(s)
		}
		return telem.NewSeries(samples)
	}

	// write writes value(s) to data at each stamp of seconds, and returns the clock of
	// the samples.
	write := func(
		ctx SpecContext,
		data channel.Channel,
		seconds []float64,
		value func(float64) float32,
	) channel.Key {
		GinkgoHelper()
		return writeSamples(
			ctx,
			node,
			channel.Keys{data.Key()},
			telem.NewSeries(stampsAt(seconds...)),
			samplesOf(seconds, value),
		)
	}

	// create creates the channel name, and writes value(s) at each stamp of seconds. It
	// returns the channel and the clock of the samples.
	create := func(
		ctx SpecContext,
		name string,
		seconds []float64,
		value func(float64) float32,
	) (channel.Channel, channel.Key) {
		GinkgoHelper()
		data := channel.Channel{Handle: name, DataType: telem.Float32T}
		channeltestutil.Create(ctx, node.DB, channelSvc, &data)
		return data, write(ctx, data, seconds, value)
	}

	// storeOld stores value(s) to data at each stamp of seconds, and the stamps to
	// index, as v0.62 stored them.
	storeOld := func(
		ctx SpecContext,
		index, data channel.Channel,
		seconds []float64,
		value func(float64) float32,
	) {
		GinkgoHelper()
		storeOnIndex(
			ctx,
			node,
			index,
			secs(seconds[0]),
			[]channel.Channel{index, data},
			telem.NewSeries(stampsAt(seconds...)),
			samplesOf(seconds, value),
		)
	}

	// createOld is create for a channel on the index name_time, whose samples v0.62
	// stored. It returns the channel and its index.
	createOld := func(
		ctx SpecContext,
		name string,
		seconds []float64,
		value func(float64) float32,
	) (channel.Channel, channel.Channel) {
		GinkgoHelper()
		index, data := createIndexedPair(ctx, node, channelSvc, name)
		storeOld(ctx, index, data, seconds, value)
		return data, index
	}

	// seconds and tens give a sample the value of its stamp in seconds, or ten times
	// it.
	seconds := func(s float64) float32 { return float32(s) }
	tens := func(s float64) float32 { return float32(10 * s) }

	// createPaced creates calc with the channel that its expression names first as its
	// primary input.
	createPaced := func(
		ctx SpecContext,
		calc calctestutil.Calculation,
	) (channel.Channel, error) {
		first, _, _ := strings.Cut(strings.TrimPrefix(calc.Expression, "return "), " ")
		var primary channel.Channel
		if err := channelSvc.NewRetrieve().
			Where(channel.MatchHandles(first)).
			Entry(&primary).
			Exec(ctx, node.DB); err != nil {
			return channel.Channel{}, err
		}
		calc.Primary = new(primary.Key())
		return creator.Create(ctx, calc)
	}

	// read returns the series of each key over a read of cfg in steps of span.
	read := func(
		ctx SpecContext,
		cfg iterator.Config,
		span telem.TimeSpan,
	) map[channel.Key][]telem.Series {
		GinkgoHelper()
		if cfg.Bounds.IsZero() {
			cfg.Bounds = telem.TimeRangeMax
		}
		iter := MustSucceed(iteratorSvc.Open(ctx, cfg))
		out := make(map[channel.Key][]telem.Series)
		Expect(iter.SeekFirst()).To(BeTrue())
		for iter.Next(span) {
			for key, s := range iter.Value().Entries() {
				out[key] = append(out[key], s)
			}
		}
		Expect(iter.Close()).To(Succeed())
		return out
	}

	values := func(series []telem.Series) []float32 {
		return merged(series).Unmarshal[float32]()
	}
	stamps := func(series []telem.Series) []telem.TimeStamp {
		return merged(series).Unmarshal[telem.TimeStamp]()
	}
	// timesOf returns the stamp of each sample of key in fr.
	timesOf := func(fr frame.Frame, key channel.Key) []telem.TimeStamp {
		GinkgoHelper()
		var times []telem.Series
		for i, k := range fr.RawKeys() {
			if k == key && !fr.ShouldExcludeRaw(i) {
				times = append(times, MustBeOK(fr.Time(i)))
			}
		}
		return stamps(times)
	}
	// outputStamps returns the stamps of the samples of key in out.
	outputStamps := func(
		out map[channel.Key][]telem.Series,
		key channel.Key,
	) []telem.TimeStamp {
		var fr framer.Frame
		for k, series := range out {
			for _, s := range series {
				fr = fr.Append(k, s)
			}
		}
		return stamps(fr.TimeOf(key).Series)
	}

	Describe("Two clocks", func() {
		It("Should give each primary stamp the held sample of a slower input", func(
			ctx SpecContext,
		) {
			create(ctx, "held_fast", span(1, 10), seconds)
			create(ctx, "held_slow", []float64{2, 5, 8}, tens)
			calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
				Handle:     "held",
				Expression: "return held_fast + held_slow",
			}))
			out := read(
				ctx,
				iterator.Config{Keys: []channel.Key{calc.Key()}},
				iterator.AutoSpan,
			)
			Expect(values(out[calc.Key()])).To(Equal(
				[]float32{22, 23, 24, 55, 56, 57, 88, 89, 90},
			))
			Expect(stamps(timeOf(out, calc.Key()))).To(Equal(stampsAt(span(2, 10)...)))
		})

		It("Should give a read that starts after a held sample the full read's values",
			func(ctx SpecContext) {
				create(ctx, "loaded_fast", span(1, 10), seconds)
				create(ctx, "loaded_slow", []float64{2, 5, 8}, tens)
				calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
					Handle:     "loaded",
					Expression: "return loaded_fast + loaded_slow",
				}))
				out := read(
					ctx,
					iterator.Config{
						Keys:   []channel.Key{calc.Key()},
						Bounds: telem.TimeRange{Start: secs(3), End: secs(10)},
					},
					iterator.AutoSpan,
				)
				Expect(values(out[calc.Key()])).To(Equal(
					[]float32{23, 24, 55, 56, 57, 88, 89},
				))
				Expect(
					stamps(timeOf(out, calc.Key())),
				).To(Equal(stampsAt(span(3, 9)...)))
			},
		)

		DescribeTable(
			"Should hold a sample from before a change of the data type of its "+
				"input",
			func(ctx SpecContext, name string, start float64, want []float32) {
				create(ctx, name+"_fast", span(1, 10), seconds)
				slow, _ := create(ctx, name+"_slow", []float64{2, 5}, tens)
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).
						ChangeDataType(ctx, slow.Key(), telem.Int32T)
				})).To(Succeed())
				writeSamples(
					ctx,
					node,
					channel.Keys{slow.Key()},
					telem.NewSeries(stampsAt(8, 9)),
					telem.NewSeriesV[int32](80, 90),
				)
				calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
					Handle:     name,
					Expression: "return " + name + "_fast + f32(" + name + "_slow)",
				}))
				out := read(
					ctx,
					iterator.Config{
						Keys:   []channel.Key{calc.Key()},
						Bounds: telem.TimeRange{Start: secs(start), End: secs(11)},
					},
					iterator.AutoSpan,
				)
				Expect(values(out[calc.Key()])).To(Equal(want))
			},
			Entry(
				"in a read that starts before the change",
				"retyped_before",
				3.0,
				[]float32{23, 24, 55, 56, 57, 88, 99, 100},
			),
			Entry(
				"in a read that starts after the change",
				"retyped_after",
				10.0,
				[]float32{100},
			),
		)

		It(
			"Should not read a held calculated input from before a sample that does not "+
				"convert",
			func(ctx SpecContext) {
				create(ctx, "unread_fast", span(1, 10), seconds)
				slow := channel.Channel{Handle: "unread_slow", DataType: telem.StringT}
				channeltestutil.Create(ctx, node.DB, channelSvc, &slow)
				writeSamples(
					ctx,
					node,
					channel.Keys{slow.Key()},
					telem.NewSeries(stampsAt(2)),
					telem.NewSeriesV("a"),
				)
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).
						ChangeDataType(ctx, slow.Key(), telem.Float32T)
				})).To(Succeed())
				write(ctx, slow, []float64{5, 8}, tens)
				MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "unread_scaled",
					Expression: "return unread_slow * 2",
				}))
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "unread",
					Expression: "return unread_fast + unread_scaled",
				}))
				out := read(
					ctx,
					iterator.Config{
						Keys:   []channel.Key{calc.Key()},
						Bounds: telem.TimeRange{Start: secs(9), End: secs(11)},
					},
					iterator.AutoSpan,
				)
				Expect(values(out[calc.Key()])).To(Equal([]float32{169, 170}))
			},
		)

		// nested creates prefix_fast, prefix_slow, prefix_scaled as twice prefix_slow,
		// and returns prefix as prefix_fast + prefix_scaled, a calculation that joins a
		// calculated input other than its primary.
		nested := func(ctx SpecContext, prefix string) channel.Channel {
			GinkgoHelper()
			create(ctx, prefix+"_fast", span(1, 10), seconds)
			create(ctx, prefix+"_slow", []float64{2, 5, 8}, tens)
			MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     prefix + "_scaled",
				Expression: "return " + prefix + "_slow * 2",
			}))
			return MustSucceed(createPaced(ctx, calctestutil.Calculation{
				Handle:     prefix,
				Expression: "return " + prefix + "_fast + " + prefix + "_scaled",
			}))
		}

		It("Should give a read that starts after a held calculated sample the full "+
			"read's values", func(ctx SpecContext) {
			calc := nested(ctx, "nested_mid")
			out := read(
				ctx,
				iterator.Config{
					Keys:   []channel.Key{calc.Key()},
					Bounds: telem.TimeRange{Start: secs(3), End: secs(10)},
				},
				iterator.AutoSpan,
			)
			Expect(values(out[calc.Key()])).To(Equal(
				[]float32{43, 44, 105, 106, 107, 168, 169},
			))
			Expect(stamps(timeOf(out, calc.Key()))).To(Equal(stampsAt(span(3, 9)...)))
		})

		It("Should give a read that starts after the first sample the full read's "+
			"values of a join on one clock", func(ctx SpecContext) {
			fast, _ := create(ctx, "same_fast", span(1, 10), seconds)
			MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "same_scaled",
				Expression: "return same_fast * 2",
			}))
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "same",
				Expression: "return same_fast + same_scaled",
				Primary:    new(fast.Key()),
			}))
			out := read(ctx, iterator.Config{
				Keys:   []channel.Key{calc.Key()},
				Bounds: telem.TimeRange{Start: secs(3), End: secs(10)},
			}, iterator.AutoSpan)
			Expect(values(out[calc.Key()])).To(Equal(
				[]float32{9, 12, 15, 18, 21, 24, 27},
			))
			Expect(stamps(timeOf(out, calc.Key()))).To(Equal(stampsAt(span(3, 9)...)))
		})

		DescribeTable("Should give each stamp of an index that v0.62 stored once to "+
			"a calculation of it beside a join that holds stamps across a gap",
			func(ctx SpecContext, prefix string, joinFirst bool) {
				fast, index := createOld(ctx, prefix+"_fast", span(1, 4), seconds)
				storeOld(ctx, index, fast, span(11, 14), seconds)
				create(ctx, prefix+"_slow", []float64{0.5, 10.5}, tens)
				joined := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     prefix + "_joined",
					Expression: "return " + prefix + "_fast + " + prefix + "_slow",
					Primary:    new(fast.Key()),
				}))
				ticks := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     prefix + "_ticks",
					Expression: "return f32(" + prefix + "_fast_time) / 1000000000.0",
				}))
				keys := []channel.Key{joined.Key(), ticks.Key()}
				if !joinFirst {
					slices.Reverse(keys)
				}
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   keys,
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				out := make(map[channel.Key][]telem.Series)
				// A Next over the gap finds no samples and returns false.
				found := make([]bool, 0, 7)
				for range 7 {
					found = append(found, iter.Next(2*telem.Second))
					for key, s := range iter.Value().Entries() {
						out[key] = append(out[key], s)
					}
				}
				Expect(iter.Close()).To(Succeed())
				Expect(found).To(Equal(
					[]bool{true, true, false, false, false, true, true},
				))
				// A float32 holds no exact count of nanoseconds.
				ticked := values(out[ticks.Key()])
				for i, v := range ticked {
					ticked[i] = float32(math.Round(float64(v)))
				}
				Expect(ticked).To(Equal(
					[]float32{1, 2, 3, 4, 11, 12, 13, 14},
				))
				Expect(values(out[joined.Key()])).To(Equal(
					[]float32{6, 7, 8, 9, 116, 117, 118, 119},
				))
				Expect(outputStamps(out, joined.Key())).To(Equal(
					stampsAt(append(span(1, 4), span(11, 14)...)...),
				))
			},
			Entry("that comes first", "copies_first", true),
			Entry("that comes last", "copies_last", false),
		)

		It("Should read a stored clock whose stamps fall to its end", func(
			ctx SpecContext,
		) {
			fast, clock := create(ctx, "fall_fast", span(1, 4), seconds)
			// A writer of today refuses stamps that fall, but a store of an older
			// release can hold them. The next domain starts inside the fall.
			overwrite(disk, clock, stampsAt(1, 2, 3, 4), stampsAt(1, 30, 31, 4))
			Expect(write(ctx, fast, span(20, 23), seconds)).To(Equal(clock))
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "fall",
				Expression: "return fall_fast * 2",
			}))
			out := read(ctx, iterator.Config{
				Keys: []channel.Key{calc.Key()},
			}, iterator.AutoSpan)
			// A calculation gives the samples of one chunk in the order of their
			// stamps.
			Expect(stamps(timeOf(out, calc.Key()))).To(Equal(
				stampsAt(1, 4, 30, 31, 20, 21, 22, 23),
			))
			Expect(values(out[calc.Key()])).To(Equal(
				[]float32{2, 8, 4, 6, 40, 42, 44, 46},
			))
		}, NodeTimeout(time.Minute))

		// The check of converted data cuts the samples whose stamps fall. A read before
		// it meets them.
		DescribeTable("Should give a read of a held input that falls only samples at "+
			"their stored stamps, or the error of storage",
			func(ctx SpecContext, chunk int64) {
				name := fmt.Sprintf("falls_%d", chunk)
				fast, _ := create(ctx, name, span(1, 10), func(s float64) float32 {
					return float32(1000 * s)
				})
				_, clock := create(ctx, name+"_slow", []float64{1, 2, 3, 4, 9}, tens)
				overwrite(disk, clock, stampsAt(1, 2, 3, 4, 9), stampsAt(1, 5, 4, 5, 9))
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     name + "_sum",
					Expression: fmt.Sprintf("return %s + %s_slow", name, name),
					Primary:    new(fast.Key()),
				}))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:      []channel.Key{calc.Key()},
					Bounds:    telem.TimeRangeMax,
					ChunkSize: chunk,
				}))
				var got []telem.Series
				Expect(iter.SeekFirst()).To(BeTrue())
				for iter.Next(iterator.AutoSpan) {
					got = append(got, iter.Value().Get(calc.Key()).Series...)
				}
				err := errors.Join(iter.Error(), iter.Close())
				if chunk == 100 {
					Expect(err).ToNot(HaveOccurred())
				}
				var sums []float32
				if len(got) > 0 {
					sums = values(got)
				}
				if err != nil {
					Expect(err).To(MatchError(ContainSubstring("are not in order")))
				} else {
					Expect(sums).To(HaveLen(10))
				}
				for i, sum := range sums {
					// The slow channel holds 10 at 1 s, 20 and then 40 at 5 s, 30 at
					// 4 s, and 90 at 9 s.
					held := []float32{10}
					switch {
					case i >= 8:
						held = []float32{90}
					case i >= 4:
						held = []float32{20, 40}
					}
					Expect(held).To(ContainElement(sum - float32(1000*(i+1))))
				}
			},
			Entry("in chunks of 1", int64(1)),
			Entry("in chunks of 2", int64(2)),
			Entry("in chunks of 3", int64(3)),
			Entry("in chunks of 100", int64(100)),
		)

		DescribeTable("Should read on past a whole chunk of a primary that falls, or "+
			"give the error of storage",
			func(ctx SpecContext, chunk int64) {
				name := fmt.Sprintf("primary_falls_%d", chunk)
				fast, clock := create(ctx, name, span(1, 10), func(s float64) float32 {
					return float32(1000 * s)
				})
				create(ctx, name+"_slow", []float64{1, 5, 8}, tens)
				overwrite(
					disk,
					clock,
					stampsAt(span(1, 10)...),
					stampsAt(1, 7, 2, 3, 4, 5, 6, 8, 9, 10),
				)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     name + "_sum",
					Expression: fmt.Sprintf("return %s + %s_slow", name, name),
					Primary:    new(fast.Key()),
				}))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:      []channel.Key{calc.Key()},
					Bounds:    telem.TimeRangeMax,
					ChunkSize: chunk,
				}))
				var got []float32
				Expect(iter.SeekFirst()).To(BeTrue())
				for iter.Next(iterator.AutoSpan) {
					series := iter.Value().Get(calc.Key()).Series
					if len(series) > 0 {
						got = append(got, values(series)...)
					}
				}
				err := errors.Join(iter.Error(), iter.Close())
				want := []float32{1010, 2050, 8080, 9080, 10080}
				if err != nil {
					Expect(chunk).To(BeNumerically("<", 100))
					Expect(err).To(MatchError(ContainSubstring("are not in order")))
					want = want[:len(got)]
				}
				Expect(got).To(HaveExactElements(want))
			},
			Entry("in chunks of 1", int64(1)),
			Entry("in chunks of 2", int64(2)),
			Entry("in chunks of 3", int64(3)),
			Entry("in chunks of 100", int64(100)),
		)

		It("Should give a latest read the held sample of a calculated input", func(
			ctx SpecContext,
		) {
			calc := nested(ctx, "nested_latest")
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:      []channel.Key{calc.Key()},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 2,
			}))
			Expect(iter.SeekLast()).To(BeTrue())
			Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
			Expect(values(iter.Value().Get(calc.Key()).Series)).
				To(Equal([]float32{169, 170}))
			Expect(stamps(stampsOf(iter.Value(), calc.Key()).Series)).
				To(Equal(stampsAt(9, 10)))
			Expect(iter.Close()).To(Succeed())
		})

		It("Should look back a held calculated input on the channel that stamps it, "+
			"not on another channel of its clock", func(ctx SpecContext) {
			create(ctx, "base_fast", span(1, 10), seconds)
			// base_other comes first on the clock, and its last sample before 9 s lies
			// after the last sample of base_slow.
			// base_beside is in each session, so they share a clock.
			chs := []channel.Channel{
				{Handle: "base_beside", DataType: telem.Float32T},
				{Handle: "base_other", DataType: telem.Float32T},
				{Handle: "base_slow", DataType: telem.Float32T},
			}
			for i := range chs {
				channeltestutil.Create(ctx, node.DB, channelSvc, &chs[i])
			}
			session := func(
				ch channel.Channel,
				at []float64,
				value func(float64) float32,
			) channel.Key {
				GinkgoHelper()
				return writeSamples(
					ctx,
					node,
					channel.Keys{chs[0].Key(), ch.Key()},
					telem.NewSeries(stampsAt(at...)),
					samplesOf(at, value),
					samplesOf(at, value),
				)
			}
			clock := session(chs[1], []float64{1}, seconds)
			Expect(session(chs[2], []float64{2, 5, 8}, tens)).To(Equal(clock))
			late := make([]float64, 17)
			for i := range late {
				late[i] = 8.05 + float64(i)*0.05
			}
			Expect(session(chs[1], late, seconds)).To(Equal(clock))
			lead := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "base_lead",
				Expression: "return base_other",
			}))
			MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "base_scaled",
				Expression: "return base_slow * 2",
			}))
			calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
				Handle:     "base",
				Expression: "return base_fast + base_scaled",
			}))
			out := read(ctx, iterator.Config{
				Keys:   []channel.Key{lead.Key(), calc.Key()},
				Bounds: telem.TimeRange{Start: secs(9), End: telem.TimeStampMax},
			}, iterator.AutoSpan)
			Expect(values(out[calc.Key()])).To(Equal([]float32{169, 170}))
		})

		It("Should look back a held calculated input that reads an index that v0.62 "+
			"stored", func(
			ctx SpecContext,
		) {
			create(ctx, "stamped_fast", span(1, 10), seconds)
			createOld(ctx, "stamped_slow", []float64{2, 5, 8}, tens)
			MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "stamped_secs",
				Expression: "return f32(stamped_slow_time) / 1000000000.0",
			}))
			calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
				Handle:     "stamped",
				Expression: "return stamped_fast + stamped_secs",
			}))
			out := read(ctx, iterator.Config{
				Keys:   []channel.Key{calc.Key()},
				Bounds: telem.TimeRange{Start: secs(3), End: secs(10)},
			}, iterator.AutoSpan)
			Expect(values(out[calc.Key()])).To(Equal(
				[]float32{5, 6, 10, 11, 12, 16, 17},
			))
			Expect(stamps(timeOf(out, calc.Key()))).To(Equal(stampsAt(span(3, 9)...)))
		})

		It("Should hold the last sample of an input over a gap of its samples",
			func(ctx SpecContext) {
				create(ctx, "gap_fast", span(1, 25), seconds)
				slow, _ := create(ctx, "gap_slow", span(1, 5), tens)
				write(ctx, slow, span(20, 24), tens)
				calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
					Handle:     "gap",
					Expression: "return gap_fast + gap_slow",
				}))
				out := read(
					ctx,
					iterator.Config{Keys: []channel.Key{calc.Key()}},
					iterator.AutoSpan,
				)
				Expect(stamps(timeOf(out, calc.Key()))).To(Equal(
					stampsAt(span(1, 25)...),
				))
				want := make([]float32, 0, 25)
				for s := range 25 {
					fast, slow := s+1, s+1
					switch {
					case fast > 24:
						slow = 24
					case fast > 5 && fast < 20:
						slow = 5
					}
					want = append(want, float32(fast+10*slow))
				}
				Expect(values(out[calc.Key()])).To(Equal(want))
			},
		)

		DescribeTable("Should read across a gap of the primary in many chunks",
			func(ctx SpecContext, prefix string, slowPrimary bool) {
				var fastSeconds []float64
				for s := 60.0; s <= 2400; s += 10 {
					if s <= 600 || s >= 1200 {
						fastSeconds = append(fastSeconds, s)
					}
				}
				var slowSeconds []float64
				for m := 1.0; m <= 40; m++ {
					slowSeconds = append(slowSeconds, 60*m)
				}
				fast, _ := create(
					ctx,
					prefix+"_fast",
					fastSeconds,
					func(float64) float32 { return 0 },
				)
				slow, _ := create(
					ctx,
					prefix+"_slow",
					slowSeconds,
					func(s float64) float32 { return float32(s / 60) },
				)
				calc := calctestutil.Calculation{
					Handle:     prefix,
					Expression: "return " + prefix + "_fast + " + prefix + "_slow",
				}
				calc.Primary = new(fast.Key())
				primary := fastSeconds
				if slowPrimary {
					calc.Primary, primary = new(slow.Key()), slowSeconds
				}
				out := MustSucceed(creator.Create(ctx, calc))
				got := read(ctx, iterator.Config{
					Keys:      []channel.Key{out.Key()},
					ChunkSize: 4,
				}, iterator.AutoSpan)
				want := make([]float32, len(primary))
				for i, s := range primary {
					want[i] = float32(int(s) / 60)
				}
				Expect(stamps(timeOf(got, out.Key()))).To(Equal(stampsAt(primary...)))
				Expect(values(got[out.Key()])).To(Equal(want))
			},
			Entry("with the fast input as the primary", "chunks_fast_primary", false),
			Entry("with the slow input as the primary", "chunks_slow_primary", true),
		)

		DescribeTable("Should give every value of a join on a primary with gaps",
			func(ctx SpecContext, prefix string, nested bool) {
				primary := span(1, 4)
				fast, _ := create(ctx, prefix+"_fast", primary, seconds)
				for _, start := range []float64{11, 21, 31} {
					write(ctx, fast, span(start, start+3), seconds)
					primary = append(primary, span(start, start+3)...)
				}
				create(ctx, prefix+"_slow", []float64{0.5, 10.5, 20.5, 30.5}, tens)
				double := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     prefix + "_double",
					Expression: "return " + prefix + "_fast * 2",
				}))
				calc := calctestutil.Calculation{
					Handle:     prefix,
					Expression: "return " + prefix + "_fast + " + prefix + "_slow",
					Primary:    new(fast.Key()),
				}
				scale := float32(1)
				if nested {
					calc.Expression = "return " + prefix + "_double + " + prefix + "_slow"
					calc.Primary, scale = new(double.Key()), 2
				}
				joined := MustSucceed(creator.Create(ctx, calc))
				got := read(ctx, iterator.Config{
					Keys: []channel.Key{double.Key(), joined.Key()},
				}, telem.TimeSpanMax)
				doubled := make([]float32, len(primary))
				want := make([]float32, len(primary))
				for i, s := range primary {
					held := 10*float64(int(s)/10) + 0.5
					doubled[i] = float32(2 * s)
					want[i] = scale*float32(s) + float32(10*held)
				}
				Expect(values(got[double.Key()])).To(Equal(doubled))
				Expect(values(got[joined.Key()])).To(Equal(want))
				Expect(outputStamps(got, joined.Key())).To(Equal(stampsAt(primary...)))
			},
			Entry("beside another calculation of the primary", "gaps_beside", false),
			Entry("that is a calculation", "gaps_nested", true),
		)

		It("Should give the latest value at the primary's last stamp", func(
			ctx SpecContext,
		) {
			create(ctx, "latest_fast", span(1, 10), seconds)
			create(ctx, "latest_slow", span(1, 12), tens)
			calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
				Handle:     "latest",
				Expression: "return latest_fast + latest_slow",
			}))
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:   []channel.Key{calc.Key()},
				Bounds: telem.TimeRangeMax,
			}))
			Expect(iter.SeekLast()).To(BeTrue())
			Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
			data := iter.Value().Get(calc.Key()).Series
			time := stampsOf(iter.Value(), calc.Key()).Series
			Expect(values(data)[len(values(data))-1]).To(Equal(float32(110)))
			Expect(stamps(time)[len(stamps(time))-1]).To(Equal(secs(10)))
			Expect(iter.Close()).To(Succeed())
		})

		It("Should seek at or before the largest stamp and read back the latest value",
			func(ctx SpecContext) {
				create(ctx, "seek_max_fast", span(1, 10), seconds)
				create(ctx, "seek_max_slow", span(1, 12), tens)
				calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
					Handle:     "seek_max",
					Expression: "return seek_max_fast + seek_max_slow",
				}))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{calc.Key()},
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekLE(telem.TimeStampMax)).To(BeTrue())
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				data := values(iter.Value().Get(calc.Key()).Series)
				Expect(data[len(data)-1]).To(Equal(float32(110)))
				Expect(iter.Close()).To(Succeed())
			},
		)

		It("Should give a latest read all its values after an input stopped",
			func(ctx SpecContext) {
				create(ctx, "latest_quiet_fast", span(1, 10), seconds)
				create(ctx, "latest_quiet_slow", span(1, 3), tens)
				calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
					Handle:     "latest_quiet",
					Expression: "return latest_quiet_fast + latest_quiet_slow",
				}))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:      []channel.Key{calc.Key()},
					Bounds:    telem.TimeRangeMax,
					ChunkSize: 5,
				}))
				Expect(iter.SeekLast()).To(BeTrue())
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				Expect(values(iter.Value().Get(calc.Key()).Series)).
					To(Equal([]float32{36, 37, 38, 39, 40}))
				Expect(stamps(stampsOf(iter.Value(), calc.Key()).Series)).
					To(Equal(stampsAt(6, 7, 8, 9, 10)))
				Expect(iter.Close()).To(Succeed())
			})

		It("Should give a latest read its stamps in the order of its values after a "+
			"write of older samples", func(ctx SpecContext) {
			data, _ := create(ctx, "latest_older", span(11, 20), seconds)
			write(ctx, data, span(1, 10), seconds)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle: "latest_older_double", Expression: "return latest_older * 2",
			})).Key()
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys: []channel.Key{calc}, Bounds: telem.TimeRangeMax, ChunkSize: 20,
			}))
			Expect(iter.SeekLast()).To(BeTrue())
			Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
			// Both keep the order of the series, so a stamp and its value share a
			// position.
			Expect(timesOf(iter.Value(), calc)).
				To(Equal(stampsAt(span(1, 20)...)))
			Expect(values(iter.Value().Get(calc).Series)).To(Equal([]float32{
				2, 4, 6, 8, 10, 12, 14, 16, 18, 20,
				22, 24, 26, 28, 30, 32, 34, 36, 38, 40,
			}))
			Expect(iter.Close()).To(Succeed())
		})

		It("Should give a latest read the stamps of an index in the order of time "+
			"after v0.62 stored older samples", func(ctx SpecContext) {
			data, index := createOld(ctx, "latest_index", span(11, 20), seconds)
			storeOld(ctx, index, data, span(1, 10), seconds)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle: "latest_index_double", Expression: "return latest_index * 2",
			})).Key()
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys: []channel.Key{calc}, Bounds: telem.TimeRangeMax, ChunkSize: 20,
			}))
			Expect(iter.SeekLast()).To(BeTrue())
			Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
			Expect(stamps(iter.Value().Get(index.Key()).Series)).
				To(Equal(stampsAt(span(1, 20)...)))
			Expect(iter.Close()).To(Succeed())
		})

		It("Should give a latest read more values than one step of a clock reads",
			func(ctx SpecContext) {
				create(ctx, "latest_many", span(1, 50_000), seconds)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle: "latest_many_double", Expression: "return latest_many * 2",
				})).Key()
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:      []channel.Key{calc},
					Bounds:    telem.TimeRangeMax,
					ChunkSize: 40_000,
				}))
				Expect(iter.SeekLast()).To(BeTrue())
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				latest := values(iter.Value().Get(calc).Series)
				Expect(latest).To(HaveLen(40_000))
				Expect(latest[0]).To(BeEquivalentTo(2 * 10_001))
				Expect(latest[39_999]).To(BeEquivalentTo(2 * 50_000))
				Expect(iter.Close()).To(Succeed())
			})

		Describe("Latest", func() {
			// calculate creates the calculation name of expression.
			calculate := func(
				ctx SpecContext,
				name, expression string,
				operations ...calculation.Operation,
			) channel.Key {
				GinkgoHelper()
				return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     name,
					Expression: "return " + expression,
					Operations: operations,
				})).Key()
			}
			// paced is calculate with the first channel of expression as the primary.
			paced := func(ctx SpecContext, name, expression string) channel.Key {
				GinkgoHelper()
				return MustSucceed(createPaced(ctx, calctestutil.Calculation{
					Handle: name, Expression: "return " + expression,
				})).Key()
			}
			// open opens a read of keys in chunks of chunkSize, after its last sample.
			open := func(
				ctx SpecContext,
				chunkSize int64,
				keys ...channel.Key,
			) *iterator.Iterator {
				GinkgoHelper()
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys: keys, Bounds: telem.TimeRangeMax, ChunkSize: chunkSize,
				}))
				iter.SeekLast()
				return iter
			}

			It("Should give each calculation its newest value", func(ctx SpecContext) {
				create(ctx, "newest_fast", span(1, 40), seconds)
				create(ctx, "newest_slow", span(1, 3), tens)
				dense := calculate(ctx, "newest_dense", "newest_fast * 2")
				held := paced(ctx, "newest_held", "newest_slow + newest_fast")
				iter := open(ctx, 1, dense, held)
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				Expect(values(iter.Value().Get(dense).Series)).To(Equal([]float32{80}))
				Expect(values(iter.Value().Get(held).Series)).To(Equal([]float32{33}))
				Expect(iter.Close()).To(Succeed())
			})

			It("Should give no value for an input with no sample, and none for a "+
				"calculation of it", func(ctx SpecContext) {
				create(ctx, "never_fast", span(1, 40), seconds)
				slow := channel.Channel{Handle: "never_slow", DataType: telem.Float32T}
				channeltestutil.Create(ctx, node.DB, channelSvc, &slow)
				sum := calculate(ctx, "never_sum", "never_fast + never_slow")
				chain := calculate(ctx, "never_chain", "never_sum * 2")
				iter := open(ctx, 1, sum, chain)
				Expect(iter.Prev(iterator.AutoSpan)).To(BeFalse())
				Expect(iter.Prev(iterator.AutoSpan)).To(BeFalse())
				Expect(iter.Close()).To(Succeed())
			})

			It(
				"Should give every value after the first sample of a late input, and none "+
					"before it, through a chain",
				func(ctx SpecContext) {
					create(ctx, "late_fast", span(1, 40), seconds)
					create(ctx, "late_slow", []float64{39}, tens)
					calculate(ctx, "late_sum", "late_fast + late_slow")
					chain := calculate(ctx, "late_chain", "late_sum * 2")
					iter := open(ctx, 5, chain)
					Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
					Expect(values(iter.Value().Get(chain).Series)).
						To(Equal([]float32{858, 860}))
					Expect(iter.Prev(iterator.AutoSpan)).To(BeFalse())
					Expect(iter.Close()).To(Succeed())
				},
			)

			It(
				"Should give the values at the end of a primary that stopped before the "+
					"other input",
				func(ctx SpecContext) {
					create(ctx, "stopped_primary", span(1, 6), seconds)
					create(ctx, "stopped_other", span(1, 40), tens)
					calc := paced(ctx, "stopped", "stopped_primary + stopped_other")
					iter := open(ctx, 2, calc)
					Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
					Expect(
						values(iter.Value().Get(calc).Series),
					).To(Equal([]float32{55, 66}))
					Expect(iter.Close()).To(Succeed())
				},
			)

			It(
				"Should give each stamp once when the read also asks for the clock of the "+
					"values, an index that v0.62 stored",
				func(ctx SpecContext) {
					_, index := createOld(ctx, "clock_fast", span(1, 8), seconds)
					create(ctx, "clock_slow", []float64{6}, tens)
					calc := paced(ctx, "clock_sum", "clock_fast + clock_slow")
					iter := open(ctx, 5, calc, index.Key())
					Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
					Expect(values(iter.Value().Get(calc).Series)).
						To(Equal([]float32{66, 67, 68}))
					Expect(timesOf(iter.Value(), calc)).To(Equal(stampsAt(6, 7, 8)))
					Expect(stamps(iter.Value().Get(index.Key()).Series)).
						To(ConsistOf(stampsAt(4, 5, 6, 7, 8)))
					Expect(iter.Close()).To(Succeed())
				},
			)

			It("Should give each value of a stamp that repeats once, page by page",
				func(ctx SpecContext) {
					// A store of an older release can hold a stamp more than once.
					_, clock := create(ctx, "equal_in", span(1, 7), seconds)
					overwrite(
						disk,
						clock,
						stampsAt(span(1, 7)...),
						stampsAt(1, 2, 3, 4, 5, 5, 5),
					)
					calc := calculate(ctx, "equal", "equal_in * 2")
					iter := open(ctx, 2, calc)
					var pages [][]float32
					for len(pages) < 8 && iter.Prev(iterator.AutoSpan) {
						pages = append(pages, values(iter.Value().Get(calc).Series))
					}
					Expect(iter.Error()).To(Succeed())
					Expect(pages).To(Equal([][]float32{
						{12, 14}, {8, 10}, {4, 6}, {2},
					}))
					Expect(iter.Close()).To(Succeed())
				},
			)

			It("Should give no more values than the chunk size of a calculation that "+
				"reads a running average", func(ctx SpecContext) {
				create(ctx, "capped_fast", span(1, 40), seconds)
				create(ctx, "capped_slow", span(1, 3), tens)
				calculate(ctx, "capped_average", "capped_slow",
					calculation.Operation{Variant: calculation.AvgOperation{}})
				calc := paced(
					ctx, "capped", "capped_fast + capped_slow + capped_average",
				)
				iter := open(ctx, 2, calc)
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				Expect(values(iter.Value().Get(calc).Series)).To(HaveLen(2))
				Expect(iter.Close()).To(Succeed())
			})

			// beside creates a calculation that gives twice its input at each sample.
			beside := func(ctx SpecContext, name string) channel.Key {
				GinkgoHelper()
				create(ctx, name+"_beside_in", span(1, 40), seconds)
				return calculate(ctx, name+"_beside", name+"_beside_in * 2")
			}

			DescribeTable("Should end with the error of the newest sample that fails",
				func(ctx SpecContext, name, expression, message string, text bool) {
					data, _ := create(ctx, name+"_in", span(1, 40), seconds)
					if text {
						writeWith(ctx, node, framer.WriterConfig{
							Keys: channel.Keys{data.Key()},
							DataTypes: map[channel.Key]telem.DataType{
								data.Key(): telem.StringT,
							},
						}, telem.NewSeriesSecondsTSV(41, 42), telem.NewSeriesV("a", "b"))
					}
					iter := open(
						ctx, 1, calculate(ctx, name, expression), beside(ctx, name),
					)
					Expect(iter.Prev(iterator.AutoSpan)).To(BeFalse())
					Expect(iter.Value().Count()).To(BeZero())
					Expect(iter.Error()).To(MatchError(ContainSubstring(message)))
					Expect(iter.Close()).To(MatchError(ContainSubstring(message)))
				},
				Entry(
					"in the calculation",
					"failing",
					"f32(100 / i64(failing_in * 0.0))",
					"integer divide by zero",
					false,
				),
				Entry("to convert after a type change", "unconverted",
					"unconverted_in * 2", "cannot convert a string series to float32",
					true),
			)

			It(
				"Should give the values after an old sample that fails, and its error on "+
					"the next step back",
				func(ctx SpecContext) {
					create(ctx, "late_error_in", span(1, 40), func(s float64) float32 {
						if s == 20 {
							return 0
						}
						return 2
					})
					// The window gives fewer values than it takes samples, so the read
					// goes back past the first chunk.
					sparse := calculate(
						ctx,
						"late_error",
						"f32(100 / i64(late_error_in))",
						calculation.Operation{Variant: calculation.AvgOperation{
							Duration: new(4 * telem.Second),
						}},
					)
					dense := beside(ctx, "late_error")
					iter := open(ctx, 5, sparse, dense)
					Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
					Expect(iter.Error()).To(Succeed())
					Expect(
						values(iter.Value().Get(sparse).Series),
					).To(Equal([]float32{50, 50}))
					Expect(values(iter.Value().Get(dense).Series)).
						To(Equal([]float32{72, 74, 76, 78, 80}))
					Expect(iter.Prev(iterator.AutoSpan)).To(BeFalse())
					failed := MatchError(ContainSubstring("integer divide by zero"))
					Expect(iter.Error()).To(failed)
					Expect(iter.Close()).To(failed)
				},
			)

			It(
				"Should give each sample of a dense and a sparse calculation once, with "+
					"each stamp of their clock once in a frame",
				func(ctx SpecContext) {
					_, clock := create(ctx, "walk_fast", span(1, 12), seconds)
					create(ctx, "walk_slow", []float64{5}, tens)
					dense := calculate(ctx, "walk_dense", "walk_fast * 2")
					sparse := paced(ctx, "walk_sparse", "walk_fast + walk_slow")
					// The windows give fewer values than they take samples, so this one
					// goes further back than the others.
					average := calculate(ctx, "walk_average", "walk_fast",
						calculation.Operation{Variant: calculation.AvgOperation{
							Duration: new(4 * telem.Second),
						}})
					alone := func(key channel.Key) []float32 {
						GinkgoHelper()
						return values(read(ctx, iterator.Config{
							Keys: []channel.Key{key},
						}, iterator.AutoSpan)[key])
					}
					iter := open(ctx, 3, dense, sparse, average)
					got := make(map[channel.Key][]float32)
					at := make(map[channel.Key][]telem.TimeStamp)
					for steps := 0; iter.Prev(iterator.AutoSpan); steps++ {
						Expect(steps).To(BeNumerically("<", 12))
						for _, key := range []channel.Key{dense, sparse} {
							v := values(iter.Value().Get(key).Series)
							Expect(len(v)).To(BeNumerically("<=", 3))
							got[key] = append(v, got[key]...)
							at[key] = append(timesOf(iter.Value(), key), at[key]...)
						}
						timesOf(iter.Value(), average)
						sent := stamps(iter.Value().Get(clock).Series)
						slices.Sort(sent)
						Expect(slices.Compact(slices.Clone(sent))).To(Equal(sent))
					}
					Expect(got[dense]).To(Equal(alone(dense)))
					Expect(at[dense]).To(Equal(stampsAt(span(1, 12)...)))
					Expect(got[sparse]).To(Equal(alone(sparse)))
					Expect(at[sparse]).To(Equal(stampsAt(span(5, 12)...)))
					for n, stamp := range at[sparse] {
						second := float32(stamp / telem.SecondTS)
						Expect(got[sparse][n]).To(Equal(second + 50))
					}
					Expect(iter.Close()).To(Succeed())
				},
			)

			It("Should go on from the position of each calculation, until a seek", func(
				ctx SpecContext,
			) {
				create(ctx, "position_fast", span(1, 12), seconds)
				create(ctx, "position_short", span(1, 6), tens)
				dense := calculate(ctx, "position_dense", "position_fast * 2")
				sparse := paced(
					ctx, "position_sparse", "position_short + position_fast",
				)
				iter := open(ctx, 2, dense, sparse)
				expect := func(ok bool, d, s []float32) {
					GinkgoHelper()
					Expect(ok).To(BeTrue())
					Expect(values(iter.Value().Get(dense).Series)).To(Equal(d))
					Expect(values(iter.Value().Get(sparse).Series)).To(Equal(s))
				}
				expect(
					iter.Prev(iterator.AutoSpan),
					[]float32{22, 24},
					[]float32{55, 66},
				)
				expect(
					iter.Prev(iterator.AutoSpan),
					[]float32{18, 20},
					[]float32{33, 44},
				)
				expect(iter.Prev(telem.Second), []float32{16}, []float32{22})
				expect(iter.Next(2*telem.Second), []float32{18, 20}, []float32{33, 44})
				Expect(iter.SeekFirst()).To(BeTrue())
				expect(iter.Next(2*telem.Second), []float32{2, 4}, []float32{11, 22})
				Expect(iter.Close()).To(Succeed())
			})

			It("Should give a running average the same values alone and beside a "+
				"sparse calculation", func(ctx SpecContext) {
				create(ctx, "average_fast", span(1, 40), seconds)
				create(ctx, "average_slow", span(1, 3), tens)
				average := calculate(ctx, "average_average", "average_fast",
					calculation.Operation{Variant: calculation.AvgOperation{}})
				sparse := paced(ctx, "average_sparse", "average_slow + average_fast")
				walk := func(keys ...channel.Key) [][]float32 {
					GinkgoHelper()
					iter := open(ctx, 4, keys...)
					steps := []func(telem.TimeSpan) bool{
						iter.Prev,
						iter.Prev,
						iter.Next,
					}
					got := make([][]float32, 0, len(steps))
					for _, step := range steps {
						Expect(step(iterator.AutoSpan)).To(BeTrue())
						got = append(got, values(iter.Value().Get(average).Series))
					}
					Expect(iter.Close()).To(Succeed())
					return got
				}
				alone := walk(average)
				Expect(alone[0]).To(Equal([]float32{38.5}))
				Expect(alone[1]).To(Equal([]float32{34.5}))
				Expect(walk(average, sparse)).To(Equal(alone))
			})
		})

		DescribeTable("Should give an average the same values in each direction",
			func(ctx SpecContext, name string, chunkSize int64) {
				create(ctx, name+"_fast", span(1, 40), seconds)
				create(ctx, name+"_slow", span(1, 9), tens)
				calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
					Handle:     name,
					Expression: "return " + name + "_fast + " + name + "_slow",
					Operations: []calculation.Operation{{
						Variant: calculation.AvgOperation{
							Duration: new(4 * telem.Second),
						},
					}},
				}))
				// add checks each average of fr against its window, and returns its
				// stamps.
				add := func(fr framer.Frame) []telem.TimeStamp {
					GinkgoHelper()
					at := stamps(stampsOf(fr, calc.Key()).Series)
					for i, v := range values(fr.Get(calc.Key()).Series) {
						var (
							s        = int(at[i] / telem.SecondTS)
							sum, num float32
						)
						for in := max(1, s-s%4); in <= s; in++ {
							sum, num = sum+float32(in+10*min(in, 9)), num+1
						}
						Expect(v).To(BeNumerically("~", sum/num, 1e-3), "at %d s", s)
					}
					return at
				}
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:      []channel.Key{calc.Key()},
					Bounds:    telem.TimeRangeMax,
					ChunkSize: chunkSize,
				}))
				Expect(iter.SeekLast()).To(BeTrue())
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				last := add(iter.Value())
				Expect(last).ToNot(BeEmpty())
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				before := add(iter.Value())
				Expect(before).ToNot(BeEmpty())
				Expect(before[len(before)-1]).To(BeNumerically("<", last[0]))
				Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
				Expect(add(iter.Value())).ToNot(BeEmpty())
				Expect(iter.Close()).To(Succeed())
			},
			Entry("in chunks of 1", "walk_1", int64(1)),
			Entry("in chunks of 3", "walk_3", int64(3)),
		)

		It("Should return true from a Prev over samples that give no value",
			func(ctx SpecContext) {
				create(ctx, "prev_none_fast", span(1, 10), seconds)
				create(ctx, "prev_none_slow", []float64{7}, tens)
				calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
					Handle:     "prev_none",
					Expression: "return prev_none_fast + prev_none_slow",
				}))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{calc.Key()},
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekLast()).To(BeTrue())
				var (
					back  []float32
					steps int
				)
				for ; iter.Prev(2 * telem.Second); steps++ {
					Expect(steps).To(BeNumerically("<", 5))
					back = append(values(iter.Value().Get(calc.Key()).Series), back...)
				}
				Expect(steps).To(Equal(5))
				Expect(back).To(Equal([]float32{77, 78, 79, 80}))
				Expect(iter.Close()).To(Succeed())
			})

		It("Should hold a sample from one day before the read start", func(
			ctx SpecContext,
		) {
			const day = 86_400
			create(ctx, "day_fast", span(day+1, day+5), seconds)
			create(ctx, "day_slow", []float64{1}, tens)
			calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
				Handle:     "day",
				Expression: "return day_fast + day_slow",
			}))
			out := read(ctx, iterator.Config{
				Keys:   []channel.Key{calc.Key()},
				Bounds: telem.TimeRange{Start: secs(day + 1), End: secs(day + 4)},
			}, iterator.AutoSpan)
			Expect(values(out[calc.Key()])).To(Equal(
				[]float32{day + 11, day + 12, day + 13},
			))
		})

		It("Should reduce the output of a point limit read", func(ctx SpecContext) {
			create(ctx, "limited_fast", span(1, 100), seconds)
			var slow []float64
			for s := 1.0; s <= 100; s += 4 {
				slow = append(slow, s)
			}
			create(ctx, "limited_slow", slow, tens)
			calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
				Handle:     "limited",
				Expression: "return limited_fast + limited_slow",
			}))
			keys := []channel.Key{calc.Key()}
			full := read(ctx, iterator.Config{Keys: keys}, iterator.AutoSpan)
			limited := read(ctx, iterator.Config{
				Keys: keys,
				Reduction: telem.Reduction{Variant: telem.LimitReduction{
					Aggregation: telem.AggregationDecimate,
					PointLimit:  10,
				}},
			}, iterator.AutoSpan)
			at := make(map[telem.TimeStamp]float32)
			for i, st := range stamps(timeOf(full, calc.Key())) {
				at[st] = values(full[calc.Key()])[i]
			}
			got := stamps(timeOf(limited, calc.Key()))
			Expect(got).To(HaveLen(10))
			Expect(values(limited[calc.Key()])).To(HaveLen(len(got)))
			for i, st := range got {
				Expect(values(limited[calc.Key()])[i]).To(Equal(at[st]))
			}
		})

		It("Should give each output stamp once over Prev chunks", func(
			ctx SpecContext,
		) {
			create(ctx, "prev_fast", span(1, 20), seconds)
			create(ctx, "prev_slow", []float64{1, 4, 7, 10, 13, 16, 19}, tens)
			calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
				Handle:     "prev",
				Expression: "return prev_fast + prev_slow",
			}))
			cfg := iterator.Config{
				Keys:      []channel.Key{calc.Key()},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 3,
			}
			forward := read(ctx, cfg, iterator.AutoSpan)
			iter := MustSucceed(iteratorSvc.Open(ctx, cfg))
			var backward []telem.TimeStamp
			Expect(iter.SeekLast()).To(BeTrue())
			for iter.Prev(iterator.AutoSpan) {
				backward = append(
					stamps(stampsOf(iter.Value(), calc.Key()).Series),
					backward...,
				)
			}
			Expect(iter.Close()).To(Succeed())
			Expect(backward).To(Equal(stamps(timeOf(forward, calc.Key()))))
		})

		It("Should give a fixed span the output of its stamps", func(ctx SpecContext) {
			create(ctx, "fixed_fast", span(1, 12), seconds)
			create(ctx, "fixed_slow", []float64{1, 3, 5, 7, 9, 11}, tens)
			calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
				Handle:     "fixed",
				Expression: "return fixed_fast + fixed_slow",
			}))
			cfg := iterator.Config{
				Keys:      []channel.Key{calc.Key()},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 5,
			}
			auto := read(ctx, cfg, iterator.AutoSpan)
			iter := MustSucceed(iteratorSvc.Open(ctx, cfg))
			Expect(iter.SeekFirst()).To(BeTrue())
			var (
				data, time []telem.Series
				start      = secs(1)
			)
			for iter.Next(2 * telem.Second) {
				got := stamps(stampsOf(iter.Value(), calc.Key()).Series)
				Expect(got).To(HaveEach(SatisfyAll(
					BeNumerically(">=", start),
					BeNumerically("<", start.Add(2*telem.Second)),
				)))
				start = start.Add(2 * telem.Second)
				data = append(data, iter.Value().Get(calc.Key()).Series...)
				time = append(time, stampsOf(iter.Value(), calc.Key()).Series...)
			}
			Expect(iter.Close()).To(Succeed())
			Expect(values(data)).To(Equal(values(auto[calc.Key()])))
			Expect(stamps(time)).To(Equal(stamps(timeOf(auto, calc.Key()))))
		})

		It("Should give a stored channel read beside a calculation its own stamps",
			func(ctx SpecContext) {
				create(ctx, "beside_fast", span(1, 10), seconds)
				slow, _ := create(ctx, "beside_slow", []float64{2, 5, 8}, tens)
				calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
					Handle:     "beside",
					Expression: "return beside_fast + beside_slow",
				}))
				plain := read(ctx, iterator.Config{
					Keys: []channel.Key{slow.Key()},
				}, iterator.AutoSpan)
				both := read(ctx, iterator.Config{
					Keys: []channel.Key{calc.Key(), slow.Key()},
				}, iterator.AutoSpan)
				Expect(values(both[slow.Key()])).To(Equal(values(plain[slow.Key()])))
				Expect(outputStamps(plain, slow.Key())).To(Equal(stampsAt(2, 5, 8)))
				Expect(outputStamps(both, slow.Key())).To(Equal(stampsAt(2, 5, 8)))
				Expect(values(both[calc.Key()])).To(HaveLen(9))
			},
		)

		It(
			"Should give an input index that v0.62 stored, read beside its calculation, "+
				"its own stamps",
			func(ctx SpecContext) {
				_, fastIndex := createOld(ctx, "own_fast", span(1, 10), seconds)
				create(ctx, "own_slow", []float64{2, 5, 8}, tens)
				calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
					Handle:     "own",
					Expression: "return own_fast + own_slow",
				}))
				out := read(ctx, iterator.Config{
					Keys: []channel.Key{calc.Key(), fastIndex.Key()},
				}, iterator.AutoSpan)
				Expect(stamps(out[fastIndex.Key()])).To(Equal(stampsAt(span(1, 10)...)))
				Expect(values(out[calc.Key()])).To(HaveLen(9))
			},
		)

		It("Should read back from the start of the last Next, as a stored read does",
			func(ctx SpecContext) {
				fast, _ := create(ctx, "back_fast", span(1, 12), seconds)
				create(ctx, "back_slow", []float64{1, 3, 5, 7, 9, 11}, tens)
				calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
					Handle:     "back",
					Expression: "return back_fast + back_slow",
				}))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{calc.Key(), fast.Key()},
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(4 * telem.Second)).To(BeTrue())
				Expect(iter.Next(4 * telem.Second)).To(BeTrue())
				Expect(iter.Prev(4 * telem.Second)).To(BeTrue())
				Expect(stamps(iter.Value().TimeOf(fast.Key()).Series)).
					To(Equal(stampsAt(1, 2, 3, 4)))
				Expect(stamps(iter.Value().TimeOf(calc.Key()).Series)).
					To(Equal(stampsAt(1, 2, 3, 4)))
				Expect(iter.Close()).To(Succeed())
			},
		)

		It(
			"Should read back from the end after a Next past the end, as a stored read does",
			func(ctx SpecContext) {
				fast, _ := create(ctx, "end_fast", span(1, 12), seconds)
				create(ctx, "end_slow", []float64{1, 3, 5, 7, 9, 11}, tens)
				calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
					Handle:     "end_back",
					Expression: "return end_fast + end_slow",
				}))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{calc.Key(), fast.Key()},
					Bounds: telem.TimeRange{Start: secs(1), End: secs(9)},
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(4 * telem.Second)).To(BeTrue())
				Expect(iter.Next(4 * telem.Second)).To(BeTrue())
				Expect(iter.Next(4 * telem.Second)).To(BeFalse())
				Expect(iter.Prev(4 * telem.Second)).To(BeTrue())
				Expect(stamps(iter.Value().TimeOf(fast.Key()).Series)).
					To(Equal(stampsAt(5, 6, 7, 8)))
				Expect(stamps(iter.Value().TimeOf(calc.Key()).Series)).
					To(Equal(stampsAt(5, 6, 7, 8)))
				Expect(iter.Close()).To(Succeed())
			},
		)
	})

	Describe("No primary", func() {
		// every returns n seconds from first, step apart.
		every := func(first, step float64, n int) []float64 {
			out := make([]float64, n)
			for i := range out {
				out[i] = first + step*float64(i)
			}
			return out
		}
		// sum creates prefix_a and prefix_b, each with a stretch of samples for each
		// element of its seconds, and returns prefix as prefix_a + prefix_b.
		sum := func(
			ctx SpecContext,
			prefix string,
			a, b [][]float64,
		) channel.Channel {
			GinkgoHelper()
			for _, in := range []struct {
				name      string
				stretches [][]float64
				value     func(float64) float32
			}{{prefix + "_a", a, seconds}, {prefix + "_b", b, tens}} {
				data, _ := create(ctx, in.name, in.stretches[0], in.value)
				for _, stretch := range in.stretches[1:] {
					write(ctx, data, stretch, in.value)
				}
			}
			return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     prefix,
				Expression: "return " + prefix + "_a + " + prefix + "_b",
			}))
		}
		// output is an output of a calculation, with its number on the clock.
		type output struct {
			stamp  telem.TimeStamp
			value  float32
			number telem.Alignment
		}
		outputsOf := func(calc channel.Channel, frames ...framer.Frame) []output {
			GinkgoHelper()
			own := compiler.OwnClock(calc.Key())
			var out []output
			for _, fr := range frames {
				data, time := fr.Get(calc.Key()).Series, fr.Get(own).Series
				Expect(time).To(HaveLen(len(data)))
				for i, d := range data {
					Expect(d.Clock).To(Equal(uint32(own)))
					Expect(time[i].AlignmentBounds()).To(Equal(d.AlignmentBounds()))
					stamps := time[i].Unmarshal[telem.TimeStamp]()
					Expect(d.TimeRange).To(Equal(
						stamps[0].Range(stamps[len(stamps)-1] + 1),
					))
					for k, v := range d.Unmarshal[float32]() {
						out = append(out, output{
							stamp:  stamps[k],
							value:  v,
							number: d.Alignment.AddSamples(uint32(k)),
						})
					}
				}
			}
			return out
		}
		// pointsOf returns the points of calc in a frame of a read reduced to the
		// smallest and the largest samples of each group.
		pointsOf := func(calc channel.Channel, fr framer.Frame) []output {
			GinkgoHelper()
			data := fr.Get(calc.Key()).Series
			time := fr.Get(compiler.OwnClock(calc.Key())).Series
			Expect(time).To(HaveLen(len(data)))
			var out []output
			for i, d := range data {
				Expect(time[i].AlignmentBounds()).To(Equal(d.AlignmentBounds()))
				stamps := time[i].Unmarshal[telem.TimeStamp]()
				Expect(d.TimeRange).To(Equal(time[i].TimeRange))
				// A series keeps its range when the one before takes its first group.
				Expect(d.TimeRange.Start).To(BeNumerically("<=", stamps[0]))
				for k, v := range d.Unmarshal[float32]() {
					out = append(out, output{
						stamp:  stamps[k],
						value:  v,
						number: d.Alignment.AddSamples(uint32(k) * d.Multiple()),
					})
				}
			}
			return out
		}
		// extremesOf returns the points of full, the outputs of one request, in groups
		// of size. The groups of a stretch of numbers that rise in one domain start at
		// its first output.
		extremesOf := func(full []output, size uint32) []output {
			var out []output
			for len(full) > 0 {
				n := 1
				for n < len(full) && full[n].number > full[n-1].number &&
					full[n].number.DomainIndex() == full[0].number.DomainIndex() {
					n++
				}
				stretch := full[:n]
				full = full[n:]
				for start := stretch[0].number; len(stretch) > 0; {
					end := start.AddSamples(size)
					k := 0
					for k < len(stretch) && stretch[k].number < end {
						k++
					}
					if k == 0 {
						start = end
						continue
					}
					low, high := 0, 0
					for i, o := range stretch[:k] {
						if o.value < stretch[low].value {
							low = i
						}
						if o.value > stretch[high].value {
							high = i
						}
					}
					points := []output{
						{stretch[0].stamp, stretch[min(low, high)].value, start},
						{
							stretch[k-1].stamp,
							stretch[max(low, high)].value,
							start.AddSamples(size / 2),
						},
					}
					// The last group of a stretch takes no number past its last output.
					if held := uint32(
						stretch[k-1].number-start,
					) + 1; k == len(
						stretch,
					) {
						if points[1].number = start.AddSamples(
							min(size, held) / 2,
						); held == 1 {
							points = points[:1]
						}
					}
					out = append(out, points...)
					stretch, start = stretch[k:], end
				}
			}
			return out
		}
		// outputs returns the outputs of calc in a read of bounds in chunks of size
		// samples.
		outputs := func(
			ctx SpecContext,
			calc channel.Channel,
			bounds telem.TimeRange,
			size int64,
		) []output {
			GinkgoHelper()
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:      []channel.Key{calc.Key()},
				Bounds:    bounds,
				ChunkSize: size,
			}))
			var frames []framer.Frame
			for ok := iter.SeekFirst() && iter.Next(iterator.AutoSpan); ok; {
				frames = append(frames, iter.Value())
				ok = iter.Next(iterator.AutoSpan)
			}
			Expect(iter.Close()).To(Succeed())
			return outputsOf(calc, frames...)
		}

		It("Should give an output for each sample of a fast input", func(
			ctx SpecContext,
		) {
			calc := sum(
				ctx,
				"lead",
				[][]float64{every(1, 0.25, 13)},
				[][]float64{every(1.1, 1, 3)},
			)
			got := outputs(ctx, calc, telem.TimeRangeMax, 0)
			at, values := make([]telem.TimeStamp, len(got)), make([]float32, len(got))
			for i, o := range got {
				at[i], values[i] = o.stamp, o.value
			}
			// The fast input leads from its third sample on. Before it, each sample of
			// both makes an output.
			stamps := append([]float64{1.1}, every(1.25, 0.25, 12)...)
			Expect(at).To(Equal(stampsAt(stamps...)))
			want := make([]float32, len(stamps))
			for i, s := range stamps {
				held := 11.0
				if s >= 2.1 {
					held = 21
				}
				if s >= 3.1 {
					held = 31
				}
				want[i] = float32(math.Floor(s*4)/4 + held)
			}
			Expect(values).To(Equal(want))
		})

		DescribeTable("Should give a read of a part the outputs of a full read, with "+
			"their numbers",
			func(ctx SpecContext, prefix string, a, b [][]float64) {
				calc := sum(ctx, prefix, a, b)
				full := outputs(ctx, calc, telem.TimeRangeMax, 0)
				Expect(full).ToNot(BeEmpty())
				for _, bounds := range []telem.TimeRange{
					{Start: 0, End: secs(9)},
					{Start: secs(9), End: telem.TimeStampMax},
					{Start: secs(7.3), End: secs(14.6)},
				} {
					want := slices.Clone(full)
					want = slices.DeleteFunc(want, func(o output) bool {
						return o.stamp < bounds.Start || o.stamp >= bounds.End
					})
					for _, size := range []int64{0, 3} {
						Expect(outputs(ctx, calc, bounds, size)).
							To(Equal(want), "%v in chunks of %d", bounds, size)
					}
				}
			},
			Entry("with a fast input that leads", "part_lead",
				[][]float64{every(1, 0.25, 80)}, [][]float64{every(1.1, 1, 20)}),
			Entry("with two inputs at one rate", "part_even",
				[][]float64{every(1, 0.25, 80)}, [][]float64{every(1.1, 0.25, 80)}),
			Entry("with two slow inputs", "part_slow",
				[][]float64{every(1, 5, 4)}, [][]float64{every(3, 4, 5)}),
			Entry("with a fast input that stops", "part_stops",
				[][]float64{every(1, 0.25, 30)}, [][]float64{every(1.1, 1, 20)}),
			Entry("with an input in several stretches", "part_sessions",
				[][]float64{every(1, 0.25, 80)}, [][]float64{{2}, {8}, {14}}),
		)

		It("Should give a latest read the last outputs beside an old setpoint", func(
			ctx SpecContext,
		) {
			calc := sum(ctx, "typed", [][]float64{every(1, 0.1, 100)}, [][]float64{{1}})
			full := outputs(ctx, calc, telem.TimeRangeMax, 0)
			Expect(full).To(HaveLen(100))
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys: channel.Keys{
					calc.Key(),
				},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 5,
			}))
			Expect(iter.SeekLast()).To(BeTrue())
			for end := 100; end > 0; end -= 5 {
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				Expect(outputsOf(calc, iter.Value())).To(Equal(full[end-5 : end]))
			}
			Expect(iter.Prev(iterator.AutoSpan)).To(BeFalse())
			Expect(iter.Close()).To(Succeed())
		})

		It("Should give a read back the outputs of a full read", func(
			ctx SpecContext,
		) {
			calc := sum(
				ctx,
				"back_own",
				[][]float64{every(1, 0.25, 40)},
				[][]float64{every(1.1, 1, 10)},
			)
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys:      []channel.Key{calc.Key()},
				Bounds:    telem.TimeRangeMax,
				ChunkSize: 7,
			}))
			var frames []framer.Frame
			for ok := iter.SeekLast() && iter.Prev(iterator.AutoSpan); ok; {
				frames = append(frames, iter.Value())
				ok = iter.Prev(iterator.AutoSpan)
			}
			Expect(iter.Close()).To(Succeed())
			slices.Reverse(frames)
			Expect(outputsOf(calc, frames...)).
				To(Equal(outputs(ctx, calc, telem.TimeRangeMax, 0)))
		})

		DescribeTable("Should reduce the values and the stamps of its clock alike",
			func(ctx SpecContext, prefix string, agg telem.Aggregation) {
				// Each input moves alone, so no input leads and each sample of both
				// makes an output.
				calc := sum(
					ctx,
					prefix,
					[][]float64{{1, 11, 21}},
					[][]float64{{6, 16, 26}},
				)
				Expect(outputs(ctx, calc, telem.TimeRangeMax, 0)).To(HaveLen(5))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{calc.Key()},
					Bounds: telem.TimeRangeMax,
					Reduction: telem.Reduction{Variant: telem.LimitReduction{
						Aggregation: agg,
						PointLimit:  2,
					}},
				}))
				own := compiler.OwnClock(calc.Key())
				points := 0
				for ok := iter.SeekFirst() && iter.Next(iterator.AutoSpan); ok; {
					fr := iter.Value()
					data, time := fr.Get(calc.Key()).Series, fr.Get(own).Series
					Expect(time).To(HaveLen(len(data)))
					for i, d := range data {
						Expect(time[i].Multiple()).To(Equal(d.Multiple()))
						Expect(time[i].Alignment).To(Equal(d.Alignment))
						Expect(time[i].Len()).To(Equal(d.Len()))
						points += int(d.Len())
					}
					ok = iter.Next(iterator.AutoSpan)
				}
				Expect(points).To(And(BeNumerically(">", 0), BeNumerically("<", 5)))
				Expect(iter.Close()).To(Succeed())
			},
			Entry("with min and max", "alike_minmax", telem.AggregationMinMax),
			Entry("with averages", "alike_average", telem.AggregationAverage),
		)

		DescribeTable(
			"Should give each number once in a reduced read when an input "+
				"stops to lead and leads again",
			func(ctx SpecContext, prefix string, agg telem.Aggregation, limit uint32) {
				calc := sum(
					ctx,
					prefix,
					[][]float64{append(every(1, 0.25, 11), every(8, 0.25, 14)...)},
					[][]float64{every(1, 0.5, 24)},
				)
				full := outputs(ctx, calc, telem.TimeRangeMax, 0)
				var domains []uint32
				for _, o := range full {
					if d := o.number.DomainIndex(); len(domains) == 0 ||
						domains[len(domains)-1] != d {
						domains = append(domains, d)
					}
				}
				Expect(len(domains)).To(BeNumerically(">", len(set.New(domains...))))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{calc.Key()},
					Bounds: telem.TimeRangeMax,
					Reduction: telem.Reduction{Variant: telem.LimitReduction{
						Aggregation: agg,
						PointLimit:  limit,
					}},
				}))
				var data, time []telem.Series
				for ok := iter.SeekFirst() && iter.Next(iterator.AutoSpan); ok; {
					fr := iter.Value()
					data = append(data, fr.Get(calc.Key()).Series...)
					time = append(time, fr.Get(compiler.OwnClock(calc.Key())).Series...)
					ok = iter.Next(iterator.AutoSpan)
				}
				Expect(iter.Close()).To(Succeed())
				Expect(time).To(HaveLen(len(data)))
				Expect(len(data)).To(BeNumerically(">", 2))
				points := 0
				for i, d := range data {
					bounds := d.AlignmentBounds()
					Expect(time[i].AlignmentBounds()).To(Equal(bounds))
					Expect(time[i].Len()).To(Equal(d.Len()))
					for _, before := range data[:i] {
						b := before.AlignmentBounds()
						Expect(bounds.Lower < b.Upper && b.Lower < bounds.Upper).
							To(BeFalse(), "%v overlaps %v", bounds, b)
					}
					points += int(d.Len())
				}
				Expect(points).To(BeNumerically("<", len(full)))
				if agg != telem.AggregationMinMax {
					return
				}
				stamps := time[len(time)-1].Unmarshal[telem.TimeStamp]()
				Expect(time[0].Unmarshal[telem.TimeStamp]()[0]).To(Equal(full[0].stamp))
				Expect(stamps[len(stamps)-1]).To(Equal(full[len(full)-1].stamp))
			},
			Entry(
				"with min and max",
				"again_minmax",
				telem.AggregationMinMax,
				uint32(8),
			),
			Entry(
				"with averages",
				"again_average",
				telem.AggregationAverage,
				uint32(8),
			),
			Entry("with every nth sample", "again_decimate",
				telem.AggregationDecimate, uint32(8)),
			Entry("in groups longer than a stretch", "again_long",
				telem.AggregationMinMax, uint32(1)),
		)

		DescribeTable("Should reduce a chain as the outputs of a full read",
			func(ctx SpecContext, prefix string, offset float64) {
				const n, limit = 600, 20
				calc := sum(
					ctx,
					prefix,
					[][]float64{append(every(1, 1, n/2), every(n, 1, n/2)...)},
					[][]float64{append(
						every(1+offset, 1, n/2),
						every(n+offset, 1, n/2)...,
					)},
				)
				outer := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     prefix + "_outer",
					Expression: "return " + calc.Handle + " - " + prefix + "_a",
				}))
				for _, ch := range []channel.Channel{calc, outer} {
					for _, chunk := range []int64{0, 7, 100} {
						cfg := iterator.Config{
							Keys:      []channel.Key{ch.Key()},
							Bounds:    telem.TimeRangeMax,
							ChunkSize: chunk,
						}
						full := MustSucceed(iteratorSvc.Open(ctx, cfg))
						cfg.Reduction.Variant = telem.LimitReduction{
							Aggregation: telem.AggregationMinMax,
							PointLimit:  limit,
						}
						reduced := MustSucceed(iteratorSvc.Open(ctx, cfg))
						Expect(full.SeekFirst()).To(BeTrue())
						Expect(reduced.SeekFirst()).To(BeTrue())
						// A reduced read gives all of its points at once.
						var want []output
						for full.Next(iterator.AutoSpan) {
							want = append(want, outputsOf(ch, full.Value())...)
						}
						Expect(reduced.Next(iterator.AutoSpan)).To(BeTrue())
						fr := reduced.Value()
						var size uint32
						for _, s := range fr.Get(ch.Key()).Series {
							size = max(size, 2*s.Multiple())
						}
						Expect(size).To(BeNumerically(">", 4))
						Expect(pointsOf(ch, fr)).
							To(Equal(extremesOf(want, size)), "in chunks of %d", chunk)
						Expect(reduced.Next(iterator.AutoSpan)).To(BeFalse())
						Expect(full.Close()).To(Succeed())
						Expect(reduced.Close()).To(Succeed())
					}
				}
			},
			Entry("of equal stamps", "reduced_equal", 0.0),
			Entry("of inputs out of step", "reduced_apart", 0.5),
		)

		DescribeTable(
			"Should reduce both calculations of a chain, read from the middle, as the "+
				"outputs of a full read",
			func(ctx SpecContext, prefix string, a, b []float64, from float64) {
				calc := sum(ctx, prefix, [][]float64{a}, [][]float64{b})
				outer := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     prefix + "_outer",
					Expression: "return " + calc.Handle + " - " + prefix + "_a",
				}))
				cfg := iterator.Config{
					Keys:   []channel.Key{calc.Key(), outer.Key()},
					Bounds: telem.TimeRange{Start: secs(from), End: telem.TimeStampMax},
				}
				full := MustSucceed(iteratorSvc.Open(ctx, cfg))
				cfg.Reduction.Variant = telem.LimitReduction{
					Aggregation: telem.AggregationMinMax,
					PointLimit:  20,
				}
				reduced := MustSucceed(iteratorSvc.Open(ctx, cfg))
				Expect(full.SeekFirst()).To(BeTrue())
				Expect(reduced.SeekFirst()).To(BeTrue())
				want := make(map[channel.Key][]output)
				for full.Next(iterator.AutoSpan) {
					for _, ch := range []channel.Channel{calc, outer} {
						want[ch.Key()] = append(
							want[ch.Key()], outputsOf(ch, full.Value())...,
						)
					}
				}
				Expect(reduced.Next(iterator.AutoSpan)).To(BeTrue())
				fr := reduced.Value()
				for _, ch := range []channel.Channel{calc, outer} {
					// Each domain has groups of its own size.
					sizes := make(map[uint32]uint32)
					for _, s := range fr.Get(ch.Key()).Series {
						d := s.Alignment.DomainIndex()
						sizes[d] = max(sizes[d], 2*s.Multiple())
					}
					var points []output
					for rest := want[ch.Key()]; len(rest) > 0; {
						d, n := rest[0].number.DomainIndex(), 1
						for n < len(rest) && rest[n].number.DomainIndex() == d {
							n++
						}
						Expect(sizes).To(HaveKey(d))
						points = append(points, extremesOf(rest[:n], sizes[d])...)
						rest = rest[n:]
					}
					Expect(len(points)).To(BeNumerically("<", len(want[ch.Key()])/2))
					Expect(pointsOf(ch, fr)).To(Equal(points), ch.Handle)
				}
				Expect(full.Close()).To(Succeed())
				Expect(reduced.Close()).To(Succeed())
			},
			Entry("of inputs out of step", "middle_apart",
				every(1, 1, 600), every(1.5, 1, 600), 100.5),
			Entry("of fast inputs out of step", "middle_fast",
				every(1, 0.25, 600), every(1.125, 0.25, 600), 30.5),
			Entry("of inputs that go out of step", "middle_change",
				every(1, 1, 600),
				append(every(1, 1, 300), every(301.5, 1, 300)...), 100.0),
		)

		DescribeTable("Should keep each output of two clocks that fits the point limit",
			func(ctx SpecContext, prefix string, agg telem.Aggregation) {
				calc := sum(
					ctx,
					prefix,
					[][]float64{every(1, 1, 10)},
					[][]float64{every(1.5, 1, 10)},
				)
				// valuesOf returns the outputs of a read under a point limit.
				valuesOf := func(limit uint32) []float32 {
					GinkgoHelper()
					iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
						Keys:   []channel.Key{calc.Key()},
						Bounds: telem.TimeRangeMax,
						Reduction: telem.Reduction{Variant: telem.LimitReduction{
							Aggregation: agg,
							PointLimit:  limit,
						}},
					}))
					Expect(iter.SeekFirst()).To(BeTrue())
					Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
					series := iter.Value().Get(calc.Key()).Series
					values := make([]float32, 0, len(series))
					for _, s := range series {
						values = append(values, s.Unmarshal[float32]()...)
					}
					Expect(iter.Close()).To(Succeed())
					return values
				}
				// The first sample of a has no value of b beside it.
				Expect(valuesOf(20)).To(HaveLen(19))
				Expect(len(valuesOf(19))).To(BeNumerically("<", 19))
			},
			Entry("decimated", "fits_decimate", telem.AggregationDecimate),
			Entry("with its smallest and largest values", "fits_min_max",
				telem.AggregationMinMax),
		)

		DescribeTable("Should reduce to the point limit at each level of a chain",
			func(ctx SpecContext, prefix string, a, b []float64) {
				const limit = 20
				inner := sum(ctx, prefix, [][]float64{a}, [][]float64{b})
				outer := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     prefix + "_outer",
					Expression: "return " + inner.Handle + " - " + prefix + "_a",
				}))
				for _, ch := range []channel.Channel{inner, outer} {
					for _, agg := range []telem.Aggregation{
						telem.AggregationDecimate,
						telem.AggregationMinMax,
					} {
						iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
							Keys:   []channel.Key{ch.Key()},
							Bounds: telem.TimeRangeMax,
							Reduction: telem.Reduction{Variant: telem.LimitReduction{
								Aggregation: agg,
								PointLimit:  limit,
							}},
						}))
						// multipleOf returns the multiple of the whole groups that a
						// read from its position on gives.
						multipleOf := func() (multiple uint32) {
							GinkgoHelper()
							Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
							for _, s := range iter.Value().Get(ch.Key()).Series {
								multiple = max(multiple, s.Multiple())
							}
							return multiple
						}
						Expect(iter.SeekFirst()).To(BeTrue())
						multiple := multipleOf()
						points := iter.Value().Get(ch.Key()).Len()
						Expect(iter.SeekGE(secs(a[len(a)/2] + 0.3))).To(BeTrue())
						late := multipleOf()
						Expect(iter.Close()).To(Succeed())
						// The groups at both ends, and where an input starts to lead,
						// can hold fewer samples.
						Expect(points).To(
							BeNumerically("~", limit, 4), "%s with %s", ch.Handle, agg,
						)
						// The size of a group does not depend on where a read starts.
						Expect(late).To(Equal(multiple), "%s with %s", ch.Handle, agg)
					}
				}
			},
			Entry("of equal stamps", "limit_equal", every(1, 1, 600), every(1, 1, 600)),
			Entry("of inputs out of step", "limit_apart",
				every(1, 1, 600), every(1.5, 1, 600)),
			Entry("of an input that leads", "limit_lead",
				every(1, 0.25, 600), every(1.125, 0.25, 600)),
		)

		DescribeTable(
			"Should give a contiguous read the samples of an exact one in fewer series",
			func(
				ctx SpecContext,
				prefix string,
				chunk int64,
				back bool,
			) {
				const n = 200
				inner := sum(
					ctx,
					prefix,
					[][]float64{every(1, 1, n)},
					[][]float64{every(1, 1, n)},
				)
				outer := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     prefix + "_outer",
					Expression: "return " + inner.Handle + " - " + prefix + "_a",
				}))
				calcs := []channel.Channel{inner, outer}
				// read returns the outputs of each calculation, and the count of their
				// series.
				read := func(contiguous bool) (out [2][]output, count int) {
					GinkgoHelper()
					iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
						Keys:       channel.KeysFromChannels(calcs),
						Bounds:     telem.TimeRangeMax,
						ChunkSize:  chunk,
						Contiguous: contiguous,
					}))
					seek, move := iter.SeekFirst, iter.Next
					if back {
						seek, move = iter.SeekLast, iter.Prev
					}
					Expect(seek()).To(BeTrue())
					for move(iterator.AutoSpan) {
						fr := iter.Value()
						for i, ch := range calcs {
							// outputsOf takes the stamps from the times of the frame.
							got := outputsOf(ch, fr)
							count += len(fr.Get(ch.Key()).Series)
							if back {
								out[i] = append(got, out[i]...)
							} else {
								out[i] = append(out[i], got...)
							}
						}
					}
					Expect(iter.Close()).To(Succeed())
					return out, count
				}
				exact, series := read(false)
				contiguous, fewer := read(true)
				Expect(fewer).To(BeNumerically("<", series))
				for i := range calcs {
					Expect(contiguous[i]).To(HaveLen(len(exact[i])))
					Expect(contiguous[i][0].number).To(Equal(exact[i][0].number))
					for k, o := range contiguous[i] {
						want := exact[i][k]
						Expect(o.number).To(BeNumerically("<=", want.number))
						if k > 0 {
							// No two samples of the read have one alignment.
							Expect(o.number).
								To(BeNumerically(">", contiguous[i][k-1].number))
						}
						o.number = want.number
						Expect(o).To(Equal(want))
					}
				}
			},
			Entry("in large chunks", "contiguous_large", int64(1000), false),
			Entry("in small chunks", "contiguous_small", int64(7), false),
			Entry("backwards", "contiguous_back", int64(20), true),
		)

		It("Should give a contiguous read with a stride the samples of an exact one",
			func(ctx SpecContext) {
				calc := sum(
					ctx,
					"contiguous_stride",
					[][]float64{every(1, 1, 200)},
					[][]float64{every(1, 1, 200)},
				)
				read := func(contiguous bool) (
					values []float32,
					times []telem.TimeStamp,
				) {
					GinkgoHelper()
					iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
						Keys:       channel.Keys{calc.Key()},
						Bounds:     telem.TimeRangeMax,
						Contiguous: contiguous,
						Reduction: telem.Reduction{
							Variant: telem.StrideReduction{Factor: 3},
						},
					}))
					Expect(iter.SeekFirst()).To(BeTrue())
					for iter.Next(iterator.AutoSpan) {
						fr := iter.Value()
						for _, s := range fr.Get(calc.Key()).Series {
							values = append(values, s.Unmarshal[float32]()...)
						}
						own := compiler.OwnClock(calc.Key())
						for _, s := range fr.Get(own).Series {
							times = append(times, s.Unmarshal[telem.TimeStamp]()...)
						}
					}
					Expect(iter.Close()).To(Succeed())
					return values, times
				}
				values, times := read(false)
				Expect(times).To(Equal(stampsAt(every(1, 3, 67)...)))
				Expect(values).To(HaveLen(67))
				contiguousValues, contiguousTimes := read(true)
				Expect(contiguousTimes).To(Equal(times))
				Expect(contiguousValues).To(Equal(values))
			},
		)

		DescribeTable("Should read a calculation with no time as it does with its time",
			func(
				ctx SpecContext,
				prefix string,
				chunk int64,
				reduction telem.Reduction,
			) {
				calc := sum(
					ctx,
					prefix,
					[][]float64{every(1, 1, 40)},
					[][]float64{every(1, 1, 40)},
				)
				read := func(untimed ...channel.Key) framer.Frame {
					GinkgoHelper()
					iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
						Keys:        []channel.Key{calc.Key()},
						UntimedKeys: untimed,
						Bounds:      telem.TimeRangeMax,
						ChunkSize:   chunk,
						Reduction:   reduction,
					}))
					if chunk > 0 {
						Expect(iter.SeekLast()).To(BeTrue())
						Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
					} else {
						Expect(iter.SeekFirst()).To(BeTrue())
						Expect(iter.Next(iterator.AutoSpan)).To(BeTrue())
					}
					fr := iter.Value()
					Expect(iter.Close()).To(Succeed())
					return fr
				}
				timed, untimed := read(), read(calc.Key())
				Expect(len(timed.Get(calc.Key()).Series)).To(BeNumerically(">", 1))
				Expect(untimed.Get(calc.Key()).Series).
					To(Equal(timed.Get(calc.Key()).Series))
				Expect(untimed.Get(compiler.OwnClock(calc.Key())).Series).To(BeEmpty())
			},
			Entry("in full", "untimed_full", int64(0), telem.Reduction{}),
			Entry("backwards", "untimed_back", int64(10), telem.Reduction{}),
			Entry("reduced", "untimed_reduced", int64(0), telem.Reduction{
				Variant: telem.LimitReduction{
					Aggregation: telem.AggregationMinMax,
					PointLimit:  30,
				},
			}),
		)

		It(
			"Should give one output for the samples of one stamp, in chunks of each size",
			func(ctx SpecContext) {
				_, clock := create(ctx, "repeat_own_a", every(1, 0.25, 12), seconds)
				// A store of an older release can hold a stamp more than once.
				overwrite(
					disk,
					clock,
					stampsAt(every(1, 0.25, 12)...),
					stampsAt(1, 1.25, 1.5, 1.75, 2, 2, 2, 2, 3, 3.25, 3.5, 3.75),
				)
				create(ctx, "repeat_own_b", []float64{1}, tens)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "repeat_own",
					Expression: "return repeat_own_a + repeat_own_b",
				}))
				full := outputs(ctx, calc, telem.TimeRangeMax, 0)
				at, values := make(
					[]telem.TimeStamp,
					len(full),
				), make(
					[]float32,
					len(full),
				)
				for i, o := range full {
					at[i], values[i] = o.stamp, o.value
				}
				Expect(
					at,
				).To(Equal(stampsAt(1, 1.25, 1.5, 1.75, 2, 3, 3.25, 3.5, 3.75)))
				Expect(values).To(Equal([]float32{
					11, 11.25, 11.5, 11.75, 12.75, 13, 13.25, 13.5, 13.75,
				}))
				for _, size := range []int64{1, 2, 3} {
					Expect(outputs(ctx, calc, telem.TimeRangeMax, size)).
						To(Equal(full), "in chunks of %d", size)
				}
			},
		)

		It("Should read a chain whose last calculation waits for more samples of an "+
			"input than one chunk holds", func(ctx SpecContext) {
			// At 100 kHz the join holds a second and a half of samples.
			const (
				n    = 200_000
				step = 1e-5
			)
			inner := sum(
				ctx,
				"fast_chain",
				[][]float64{every(1, step, n)},
				[][]float64{every(1, step, n)},
			)
			outer := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "fast_chain_outer",
				Expression: "return " + inner.Handle + " - fast_chain_b",
			}))
			Expect(outputs(ctx, outer, telem.TimeRangeMax, 0)).To(HaveLen(n))
		})

		It("Should read a calculation of a calculation that has more outputs in a "+
			"chunk than an input can hold", func(ctx SpecContext) {
			const n = 33_000
			inner := sum(
				ctx,
				"out_of_step",
				[][]float64{every(1, 1, n)},
				[][]float64{every(1.5, 1, n)},
			)
			outer := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "out_of_step_outer",
				Expression: "return " + inner.Handle + " - out_of_step_a",
			}))
			got := outputs(ctx, outer, telem.TimeRangeMax, 0)
			Expect(got).To(HaveLen(2*n - 1))
			for i, o := range got {
				Expect(o.stamp).To(Equal(secs(1.5 + float64(i)/2)))
			}
		})

		It("Should read a chain of slow calculations at a cost in proportion to its "+
			"samples", func(ctx SpecContext) {
			// chain returns the bytes that a full read of a calculation of a
			// calculation of n stamps allocates.
			chain := func(prefix string, n int) uint64 {
				GinkgoHelper()
				inner := sum(
					ctx,
					prefix,
					[][]float64{every(1, 1, n)},
					[][]float64{every(1, 1, n)},
				)
				outer := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     prefix + "_outer",
					Expression: "return " + inner.Handle + " - " + prefix + "_a",
				}))
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				got := outputs(ctx, outer, telem.TimeRangeMax, 0)
				runtime.ReadMemStats(&after)
				Expect(got).To(HaveLen(n))
				for i, o := range got {
					Expect(o.stamp).To(Equal(secs(float64(i + 1))))
					Expect(o.value).To(Equal(tens(float64(i + 1))))
				}
				return after.TotalAlloc - before.TotalAlloc
			}
			small := chain("slow_chain_small", 1024)
			Expect(chain("slow_chain_large", 4096)).To(BeNumerically("<", 6*small))
		})
	})

	Describe("Operations", func() {
		DescribeTable(
			"Should give a windowed read from inside a window the values of a full read",
			func(
				ctx SpecContext,
				prefix string,
				variant calculation.OperationVariant,
				at7 float32,
			) {
				create(ctx, prefix+"_fast", span(1, 20), seconds)
				create(
					ctx,
					prefix+"_slow",
					span(1, 20),
					func(float64) float32 { return 0 },
				)
				calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
					Handle:     prefix,
					Expression: "return " + prefix + "_fast + " + prefix + "_slow",
					Operations: []calculation.Operation{{Variant: variant}},
				}))
				keys := []channel.Key{calc.Key()}
				full := read(ctx, iterator.Config{Keys: keys}, iterator.AutoSpan)
				part := read(ctx, iterator.Config{
					Keys:   keys,
					Bounds: telem.TimeRange{Start: secs(6), End: telem.TimeStampMax},
				}, iterator.AutoSpan)
				// Each window gives one value at its last sample. The window from 4 s
				// to 8 s gives its value of 4 s to 7 s at 7 s in both reads.
				fullStamps := stamps(timeOf(full, calc.Key()))
				from := slices.IndexFunc(fullStamps, func(t telem.TimeStamp) bool {
					return t >= secs(6)
				})
				Expect(fullStamps[from]).To(Equal(secs(7)))
				Expect(values(full[calc.Key()])[from]).To(Equal(at7))
				Expect(stamps(timeOf(part, calc.Key()))).To(Equal(fullStamps[from:]))
				Expect(
					values(part[calc.Key()]),
				).To(Equal(values(full[calc.Key()])[from:]))
			},
			Entry("of an average", "window_avg", calculation.AvgOperation{
				Duration: new(4 * telem.Second),
			}, float32(5.5)),
			Entry("of a min", "window_min", calculation.MinOperation{
				Duration: new(4 * telem.Second),
			}, float32(4)),
			Entry("of a max", "window_max", calculation.MaxOperation{
				Duration: new(4 * telem.Second),
			}, float32(7)),
		)

		DescribeTable(
			"Should give a windowed read of a nested calculation from inside "+
				"a window the values of a full read",
			func(
				ctx SpecContext,
				prefix string,
				windowedInput bool,
			) {
				create(ctx, prefix+"_in", span(1, 20), seconds)
				avg := []calculation.Operation{{
					Variant: calculation.AvgOperation{
						Duration: new(4 * telem.Second),
					},
				}}
				doubled := calctestutil.Calculation{
					Handle:     prefix + "_doubled",
					Expression: "return " + prefix + "_in * 2",
				}
				nested := calctestutil.Calculation{
					Handle:     prefix,
					Expression: "return " + prefix + "_doubled + 1",
				}
				if windowedInput {
					doubled.Operations = avg
				} else {
					nested.Operations = avg
				}
				MustSucceed(creator.Create(ctx, doubled))
				calc := MustSucceed(creator.Create(ctx, nested))
				keys := []channel.Key{calc.Key()}
				full := read(ctx, iterator.Config{Keys: keys}, iterator.AutoSpan)
				part := read(ctx, iterator.Config{
					Keys:   keys,
					Bounds: telem.TimeRange{Start: secs(6), End: telem.TimeStampMax},
				}, iterator.AutoSpan)
				// The window from 4 s to 8 s gives 12 at 7 s in both reads, so the
				// doubled input starts at the window, not at 6 s.
				fullStamps := stamps(timeOf(full, calc.Key()))
				from := slices.IndexFunc(fullStamps, func(t telem.TimeStamp) bool {
					return t >= secs(6)
				})
				Expect(fullStamps[from]).To(Equal(secs(7)))
				Expect(values(full[calc.Key()])[from]).To(Equal(float32(12)))
				Expect(stamps(timeOf(part, calc.Key()))).To(Equal(fullStamps[from:]))
				Expect(
					values(part[calc.Key()]),
				).To(Equal(values(full[calc.Key()])[from:]))
			},
			Entry("with the window on the calculation", "window_reader", false),
			Entry("with the window on its calculated input", "window_input", true),
		)

		It("Should start a running operation at the start of the read", func(
			ctx SpecContext,
		) {
			create(ctx, "running_fast", span(1, 10), func(s float64) float32 {
				return float32(20 - s)
			})
			create(ctx, "running_slow", span(1, 10), func(float64) float32 { return 0 })
			calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
				Handle:     "running",
				Expression: "return running_fast + running_slow",
				Operations: []calculation.Operation{{
					Variant: calculation.MaxOperation{},
				}},
			}))
			out := read(ctx, iterator.Config{
				Keys:   []channel.Key{calc.Key()},
				Bounds: telem.TimeRange{Start: secs(6), End: telem.TimeStampMax},
			}, iterator.AutoSpan)
			// A running max gives one value for each series it takes, at the last stamp
			// of the series. From 1 s, its value would be 19.
			got := stamps(timeOf(out, calc.Key()))
			Expect(got).ToNot(BeEmpty())
			Expect(got[0]).To(BeNumerically(">=", secs(6)))
			Expect(got[len(got)-1]).To(Equal(secs(10)))
			Expect(values(out[calc.Key()])).To(HaveEach(float32(14)))
		})

		It("Should give a running operation no sample past the end of each Next", func(
			ctx SpecContext,
		) {
			create(ctx, "stepped_fast", span(1, 10), seconds)
			create(ctx, "stepped_slow", span(1, 10), func(float64) float32 { return 0 })
			calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
				Handle:     "stepped",
				Expression: "return stepped_fast + stepped_slow",
				Operations: []calculation.Operation{{
					Variant: calculation.MaxOperation{},
				}},
			}))
			out := read(ctx, iterator.Config{
				Keys: []channel.Key{calc.Key()},
			}, 3*telem.Second)
			// Each Next gives the largest value up to its end.
			Expect(values(out[calc.Key()])).To(Equal([]float32{3, 6, 9, 10}))
			Expect(stamps(timeOf(out, calc.Key()))).To(Equal(stampsAt(3, 6, 9, 10)))
		})

		It("Should start a derivative at the start of the read", func(
			ctx SpecContext,
		) {
			create(ctx, "slope_fast", span(1, 10), tens)
			create(ctx, "slope_slow", span(1, 10), func(float64) float32 { return 0 })
			calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
				Handle:     "slope",
				Expression: "return slope_fast + slope_slow",
				Operations: []calculation.Operation{{
					Variant: calculation.DerivativeOperation{},
				}},
			}))
			out := read(ctx, iterator.Config{
				Keys:   []channel.Key{calc.Key()},
				Bounds: telem.TimeRange{Start: secs(6), End: telem.TimeStampMax},
			}, iterator.AutoSpan)
			// A derivative has no window, so the read takes no sample before 6 s, and
			// its first value is 0.
			Expect(stamps(timeOf(out, calc.Key()))).To(Equal(stampsAt(6, 7, 8, 9, 10)))
			Expect(merged(out[calc.Key()]).Unmarshal[float64]()).
				To(Equal([]float64{0, 10, 10, 10, 10}))
		})
	})

	Describe("Seeks", func() {
		DescribeTable(
			"Should position a calculation where a seek positions its stored inputs",
			func(
				ctx SpecContext,
				name string,
				seek func(*iterator.Iterator) bool,
				move func(*iterator.Iterator) bool,
				want []telem.TimeStamp,
			) {
				fast, _ := create(ctx, name+"_fast", span(1, 12), seconds)
				create(ctx, name+"_slow", []float64{1, 3, 5, 7, 9, 11}, tens)
				calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
					Handle:     name,
					Expression: "return " + name + "_fast + " + name + "_slow",
				}))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{calc.Key(), fast.Key()},
					Bounds: telem.TimeRange{Start: secs(2), End: secs(9)},
				}))
				seek(iter)
				Expect(move(iter)).To(BeTrue())
				Expect(
					stamps(iter.Value().TimeOf(fast.Key()).Series),
				).To(Equal(want))
				Expect(
					stamps(iter.Value().TimeOf(calc.Key()).Series),
				).To(Equal(want))
				Expect(iter.Close()).To(Succeed())
			},
			Entry(
				"Next after a seek at or before a stamp",
				"seek_le_next",
				func(i *iterator.Iterator) bool { return i.SeekLE(secs(5)) },
				func(i *iterator.Iterator) bool { return i.Next(3 * telem.Second) },
				stampsAt(5, 6, 7),
			),
			Entry(
				"Prev after a seek at or before a stamp",
				"seek_le_prev",
				func(i *iterator.Iterator) bool { return i.SeekLE(secs(5)) },
				func(i *iterator.Iterator) bool { return i.Prev(3 * telem.Second) },
				stampsAt(2, 3, 4),
			),
			Entry(
				"Prev after a seek past the bounds",
				"seek_ge_prev",
				func(i *iterator.Iterator) bool { return i.SeekGE(secs(11)) },
				func(i *iterator.Iterator) bool { return i.Prev(3 * telem.Second) },
				stampsAt(6, 7, 8),
			),
			Entry(
				"Next after a seek before the bounds",
				"seek_le_next_before",
				func(i *iterator.Iterator) bool { return i.SeekLE(secs(0)) },
				func(i *iterator.Iterator) bool { return i.Next(3 * telem.Second) },
				stampsAt(2, 3, 4),
			),
		)
	})

	Describe("SetBounds", func() {
		DescribeTable("Should need a seek, and then read as a new iterator does",
			func(
				ctx SpecContext,
				name string,
				move func(*iterator.Iterator) bool,
				failed bool,
			) {
				// The sample at 20 s fails each calculation that reads it.
				create(ctx, name+"_in", span(1, 40), func(s float64) float32 {
					if s == 20 {
						return 0
					}
					return 2
				})
				create(ctx, name+"_ok", span(1, 40), seconds)
				// The window gives fewer values than it takes samples, so a read back
				// goes past its first chunk.
				sparse := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     name + "_sparse",
					Expression: "return f32(100 / i64(" + name + "_in))",
					Operations: []calculation.Operation{{
						Variant: calculation.AvgOperation{
							Duration: new(4 * telem.Second),
						},
					}},
				})).Key()
				dense := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle: name + "_dense", Expression: "return " + name + "_ok * 2",
				})).Key()
				cfg := iterator.Config{
					Keys:      []channel.Key{sparse, dense},
					Bounds:    telem.TimeRangeMax,
					ChunkSize: 5,
				}
				bounds := telem.TimeRange{Start: secs(2), End: secs(12)}
				iter := MustSucceed(iteratorSvc.Open(ctx, cfg))
				Expect(move(iter)).To(BeTrue())
				if failed {
					Expect(iter.Prev(iterator.AutoSpan)).To(BeFalse())
					Expect(iter.Error()).
						To(MatchError(ContainSubstring("integer divide by zero")))
				}
				Expect(iter.SetBounds(bounds)).To(BeTrue())
				Expect(iter.Valid()).To(BeFalse())
				Expect(iter.Next(telem.Second)).To(BeFalse())
				Expect(iter.Prev(telem.Second)).To(BeFalse())
				Expect(iter.Error()).To(Succeed())

				cfg.Bounds = bounds
				fresh := MustSucceed(iteratorSvc.Open(ctx, cfg))
				Expect(iter.SeekLast()).To(BeTrue())
				Expect(fresh.SeekLast()).To(BeTrue())
				for step := range 2 {
					Expect(fresh.Prev(iterator.AutoSpan)).To(BeTrue())
					Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
					for _, key := range cfg.Keys {
						want := fresh.Value()
						if step == 0 {
							Expect(want.Get(key).Series).ToNot(BeEmpty())
						}
						Expect(values(iter.Value().Get(key).Series)).
							To(Equal(values(want.Get(key).Series)))
						Expect(timesOf(iter.Value(), key)).
							To(Equal(timesOf(want, key)))
					}
				}
				Expect(fresh.Close()).To(Succeed())
				Expect(iter.Close()).To(Succeed())
			},
			Entry("after a Next", "rebound_next", func(i *iterator.Iterator) bool {
				return i.SeekFirst() && i.Next(3*telem.Second)
			}, false),
			Entry("after a Prev to a position for each calculation", "rebound_prev",
				func(i *iterator.Iterator) bool {
					i.SeekLast()
					return i.Prev(iterator.AutoSpan)
				}, false),
			Entry("after an error", "rebound_error", func(i *iterator.Iterator) bool {
				i.SeekLast()
				return i.Prev(iterator.AutoSpan)
			}, true),
		)
	})

	Describe("Inputs", func() {
		It("Should read an input that a calculation names twice", func(
			ctx SpecContext,
		) {
			create(ctx, "twice", span(1, 10), seconds)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "twice_sum",
				Expression: "return twice + twice",
			}))
			out := read(
				ctx,
				iterator.Config{Keys: []channel.Key{calc.Key()}},
				iterator.AutoSpan,
			)
			Expect(values(out[calc.Key()])).To(Equal(
				[]float32{2, 4, 6, 8, 10, 12, 14, 16, 18, 20},
			))
			Expect(stamps(timeOf(out, calc.Key()))).To(Equal(stampsAt(span(1, 10)...)))
		})

		It(
			"Should read inputs of one index beside that index, all of them samples that "+
				"v0.62 stored",
			func(
				ctx SpecContext,
			) {
				index := &channel.Channel{
					Handle:   "shared_time",
					DataType: telem.TimestampT,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, index)
				})).To(Succeed())
				data := []channel.Channel{
					{
						Handle:   "shared_a",
						DataType: telem.Float32T,
					},
					{
						Handle:   "shared_b",
						DataType: telem.Float32T,
					},
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &data)
				})).To(Succeed())
				storeOnIndex(
					ctx,
					node,
					*index,
					secs(1),
					[]channel.Channel{*index, data[0], data[1]},
					telem.NewSeries(stampsAt(1, 2, 3)),
					telem.NewSeriesV[float32](1, 2, 3),
					telem.NewSeriesV[float32](10, 20, 30),
				)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle: "shared_sum",
					Expression: "return shared_a + shared_b + " +
						"f32(shared_time) / 1000000000.0",
				}))
				out := read(
					ctx,
					iterator.Config{Keys: []channel.Key{calc.Key()}},
					iterator.AutoSpan,
				)
				Expect(values(out[calc.Key()])).To(Equal([]float32{12, 24, 36}))
				Expect(stamps(timeOf(out, calc.Key()))).To(Equal(stampsAt(1, 2, 3)))
			},
		)
	})

	Describe("Constant", func() {
		// step is what one move of an iterator gives of a calculation.
		type step struct {
			stamps []telem.TimeStamp
			values []float32
		}
		// steps opens cfg for calc, and returns what each move that walk makes gives.
		// walk calls add with the result of the move, and add returns it.
		steps := func(
			ctx SpecContext,
			calc channel.Channel,
			cfg iterator.Config,
			walk func(it *iterator.Iterator, add func(ok bool) bool),
		) (all []step) {
			GinkgoHelper()
			cfg.Keys, cfg.Bounds = channel.Keys{calc.Key()}, telem.TimeRangeMax
			it := MustSucceed(iteratorSvc.Open(ctx, cfg))
			walk(it, func(ok bool) bool {
				if ok {
					fr := it.Value()
					all = append(all, step{
						stamps: stamps(fr.TimeOf(calc.Key()).Series),
						values: values(fr.Get(calc.Key()).Series),
					})
				}
				return ok
			})
			Expect(it.Close()).To(Succeed())
			return all
		}
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			// pair creates two channels, and returns a function that writes the samples
			// at to both, or to the first alone.
			pair := func(prefix string) func(alone bool, at []float64) channel.Key {
				GinkgoHelper()
				keys := make(channel.Keys, 2)
				for i, name := range []string{"a", "b"} {
					data := channel.Channel{
						Handle:   prefix + "_" + name,
						DataType: telem.Float32T,
					}
					channeltestutil.Create(ctx, node.DB, channelSvc, &data)
					keys[i] = data.Key()
				}
				return func(alone bool, at []float64) channel.Key {
					GinkgoHelper()
					samples := []telem.Series{
						samplesOf(at, seconds),
						samplesOf(at, tens),
					}
					n := len(samples)
					if alone {
						n = 1
					}
					return writeSamples(
						ctx,
						node,
						keys[:n],
						telem.NewSeries(stampsAt(at...)),
						samples[:n]...,
					)
				}
			}
			even := pair("constant")
			even(false, span(1, 5))
			even(false, span(8, 12))
			// The second channel misses the stamps of every second part.
			uneven := pair("constant_uneven")
			clocks := make([]channel.Key, 6)
			for part := range clocks {
				at := make([]float64, 20)
				for k := range at {
					at[k] = float64(1+2*part) + float64(k)/10
				}
				clocks[part] = uneven(part%2 == 1, at)
			}
			Expect(slices.Compact(clocks)).To(HaveLen(1))
			create(ctx, "constant_other", []float64{1.5, 3, 4.5, 9, 10.5}, tens)
			reset := channel.Channel{Handle: "constant_reset", DataType: telem.BooleanT}
			channeltestutil.Create(ctx, node.DB, channelSvc, &reset)
			writeSamples(
				ctx,
				node,
				channel.Keys{reset.Key()},
				telem.NewSeries(stampsAt(2.5, 9.5)),
				telem.NewSeriesV(true, true),
			)
			for _, c := range []calctestutil.Calculation{
				{Handle: "constant_five", Expression: "return f32(5.0)"},
				{Handle: "constant_ten", Expression: "return constant_five * 2"},
				{
					Handle:     "constant_kept",
					Expression: "return f32(5.0)",
					Operations: []calculation.Operation{{
						Variant: calculation.MaxOperation{
							Window: calculation.Window{Reset: new(reset.Key())},
						},
					}},
				},
			} {
				MustSucceed(creator.Create(ctx, c))
			}
		})

		DescribeTable("Should read a calculation of a constant as one that holds its "+
			"number",
			func(ctx SpecContext, name, inputs, constant, number string, paced bool) {
				calcs := make([]channel.Channel, 2)
				for i, last := range []string{constant, number} {
					c := calctestutil.Calculation{
						Handle:     fmt.Sprintf("%s_%d", name, i),
						Expression: "return " + inputs + " + " + last,
					}
					if paced {
						calcs[i] = MustSucceed(createPaced(ctx, c))
					} else {
						calcs[i] = MustSucceed(creator.Create(ctx, c))
					}
				}
				expectSame := func(
					way string,
					cfg iterator.Config,
					walk func(it *iterator.Iterator, add func(ok bool) bool),
				) {
					GinkgoHelper()
					want := steps(ctx, calcs[1], cfg, walk)
					Expect(want).ToNot(BeEmpty(), way)
					Expect(steps(ctx, calcs[0], cfg, walk)).To(Equal(want), way)
				}
				for _, chunk := range []int64{0, 1, 3} {
					cfg := iterator.Config{ChunkSize: chunk}
					for _, by := range []telem.TimeSpan{
						iterator.AutoSpan,
						2 * telem.Second,
					} {
						way := fmt.Sprintf("in chunks of %d and steps of %s", chunk, by)
						expectSame("forward "+way, cfg, func(
							it *iterator.Iterator,
							add func(bool) bool,
						) {
							Expect(it.SeekFirst()).To(BeTrue())
							for range 12 {
								add(it.Next(by))
							}
						})
						expectSame("back "+way, cfg, func(
							it *iterator.Iterator,
							add func(bool) bool,
						) {
							Expect(it.SeekLast()).To(BeTrue())
							for range 12 {
								add(it.Prev(by))
							}
						})
						expectSame("from the middle "+way, cfg, func(
							it *iterator.Iterator,
							add func(bool) bool,
						) {
							Expect(it.SeekGE(secs(4))).To(BeTrue())
							add(it.Next(by))
							add(it.Prev(by))
							Expect(it.SeekLE(secs(10))).To(BeTrue())
							add(it.Prev(by))
							add(it.Next(by))
						})
						expectSame("in other bounds "+way, cfg, func(
							it *iterator.Iterator,
							add func(bool) bool,
						) {
							Expect(it.SeekFirst()).To(BeTrue())
							add(it.Next(by))
							it.SetBounds(telem.TimeRange{Start: secs(3), End: secs(10)})
							Expect(it.SeekFirst()).To(BeTrue())
							for range 8 {
								add(it.Next(by))
							}
						})
					}
				}
				expectSame("reduced", iterator.Config{
					Reduction: telem.Reduction{Variant: telem.LimitReduction{
						Aggregation: telem.AggregationMinMax,
						PointLimit:  4,
					}},
				}, func(it *iterator.Iterator, add func(bool) bool) {
					Expect(it.SeekFirst()).To(BeTrue())
					for add(it.Next(iterator.AutoSpan)) {
					}
				})
			},
			Entry("beside one channel",
				"constant_one", "constant_a", "constant_five", "5.0", false),
			Entry("beside its primary",
				"constant_primary", "constant_a", "constant_five", "5.0", true),
			Entry("beside two channels on one clock",
				"constant_two",
				"constant_a + constant_b",
				"constant_five",
				"5.0",
				false),
			Entry("beside two channels on one clock at other stamps",
				"constant_stamps",
				"constant_uneven_a + constant_uneven_b",
				"constant_five",
				"5.0",
				false),
			Entry("beside two channels on two clocks",
				"constant_clocks",
				"constant_a + constant_other",
				"constant_five",
				"5.0",
				false),
			Entry("of a constant",
				"constant_chain", "constant_a", "constant_ten", "10.0", false),
		)

		It("Should hold a constant with a stored reset", func(ctx SpecContext) {
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "constant_with_reset",
				Expression: "return constant_a + constant_kept",
			}))
			// The stored samples of the reset also part a read, so a move can give less
			// than one of a calculation with no reset.
			joined := func(all []step) (out step) {
				for _, s := range all {
					out.stamps = append(out.stamps, s.stamps...)
					out.values = append(out.values, s.values...)
				}
				return out
			}
			want := step{
				stamps: stampsAt(slices.Concat(span(1, 5), span(8, 12))...),
				values: []float32{6, 7, 8, 9, 10, 13, 14, 15, 16, 17},
			}
			for _, chunk := range []int64{0, 1, 3} {
				cfg := iterator.Config{ChunkSize: chunk}
				Expect(joined(steps(ctx, calc, cfg, func(
					it *iterator.Iterator,
					add func(bool) bool,
				) {
					Expect(it.SeekFirst()).To(BeTrue())
					for range 20 {
						add(it.Next(iterator.AutoSpan))
					}
				}))).To(Equal(want), "forward in chunks of %d", chunk)
				back := steps(ctx, calc, cfg, func(
					it *iterator.Iterator,
					add func(bool) bool,
				) {
					Expect(it.SeekLast()).To(BeTrue())
					for range 20 {
						add(it.Prev(iterator.AutoSpan))
					}
				})
				slices.Reverse(back)
				Expect(joined(back)).To(Equal(want), "back in chunks of %d", chunk)
			}
		})

		It("Should give an output at the first stored sample", func(ctx SpecContext) {
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     "constant_first",
				Expression: "return constant_five + constant_a",
			}))
			Expect(steps(ctx, calc, iterator.Config{ChunkSize: 1}, func(
				it *iterator.Iterator,
				add func(bool) bool,
			) {
				Expect(it.SeekFirst()).To(BeTrue())
				add(it.Next(iterator.AutoSpan))
			})).To(Equal([]step{{stamps: stampsAt(1), values: []float32{6}}}))
		})
	})

	Describe("Valid", func() {
		DescribeTable("Should hold no valid data after a seek",
			func(ctx SpecContext, prefix string, calculated bool) {
				fast, _ := create(ctx, prefix+"_fast", span(1, 12), seconds)
				create(ctx, prefix+"_slow", []float64{1, 3, 5, 7, 9, 11}, tens)
				keys := []channel.Key{fast.Key()}
				if calculated {
					calc := MustSucceed(createPaced(ctx, calctestutil.Calculation{
						Handle:     prefix,
						Expression: "return " + prefix + "_fast + " + prefix + "_slow",
					}))
					keys = []channel.Key{calc.Key()}
				}
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   keys,
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Valid()).To(BeFalse())
				Expect(iter.Next(3 * telem.Second)).To(BeTrue())
				Expect(iter.Valid()).To(BeTrue())
				Expect(iter.SeekLE(secs(5))).To(BeTrue())
				Expect(iter.Valid()).To(BeFalse())
				Expect(iter.Close()).To(Succeed())
			},
			Entry("of a stored channel", "valid_stored", false),
			Entry("of a calculated channel", "valid_calc", true),
		)
	})

	Describe("Cuts", func() {
		// cutBounds reads from one to eleven seconds in steps of four seconds, so each
		// step cuts the one series that a calculation outputs at five and nine seconds.
		cutBounds := telem.TimeRange{Start: secs(1), End: secs(11)}

		// expectCut expects series to be one series cut at five and nine seconds into
		// the samples of one to four, five to eight, and nine and ten seconds.
		expectCut := func(series []telem.Series) {
			GinkgoHelper()
			Expect(series).To(HaveLen(3))
			Expect(series[0].Len()).To(BeEquivalentTo(4))
			Expect(series[1].Len()).To(BeEquivalentTo(4))
			Expect(series[2].Len()).To(BeEquivalentTo(2))
			Expect(series[0].TimeRange.End).To(Equal(secs(5)))
			Expect(series[1].TimeRange).
				To(Equal(telem.TimeRange{Start: secs(5), End: secs(9)}))
			Expect(series[2].TimeRange.Start).To(Equal(secs(9)))
			Expect(series[1].Alignment).To(Equal(series[0].Alignment.AddSamples(4)))
			Expect(series[2].Alignment).To(Equal(series[1].Alignment.AddSamples(4)))
		}

		It("Should cut a series of a fixed type inside it at the end of each step",
			func(ctx SpecContext) {
				create(ctx, "cut_fixed_in", span(1, 10), seconds)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "cut_fixed",
					Expression: "return cut_fixed_in * 2",
				}))
				out := read(
					ctx,
					iterator.Config{
						Keys:   []channel.Key{calc.Key()},
						Bounds: cutBounds,
					},
					4*telem.Second,
				)
				expectCut(out[calc.Key()])
				expectCut(timeOf(out, calc.Key()))
				Expect(out[calc.Key()][0].Unmarshal[float32]()).
					To(Equal([]float32{2, 4, 6, 8}))
				Expect(out[calc.Key()][1].Unmarshal[float32]()).
					To(Equal([]float32{10, 12, 14, 16}))
				Expect(out[calc.Key()][2].Unmarshal[float32]()).
					To(Equal([]float32{18, 20}))
			},
		)

		It("Should cut a series of a variable type inside it at the end of each step",
			func(ctx SpecContext) {
				data := &channel.Channel{
					Handle:   "cut_text_in",
					DataType: telem.StringT,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, data)
				})).To(Succeed())
				// Samples grow in length, so a cut counts bytes sample by sample.
				words := []string{
					"a", "bb", "ccc", "dddd", "eeeee",
					"f", "gg", "hhh", "iiii", "jjjjj",
				}
				writeSamples(
					ctx,
					node,
					channel.Keys{data.Key()},
					telem.NewSeries(stampsAt(span(1, 10)...)),
					telem.NewSeries(words),
				)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "cut_text",
					Expression: "return cut_text_in",
				}))
				out := read(
					ctx,
					iterator.Config{
						Keys:   []channel.Key{calc.Key()},
						Bounds: cutBounds,
					},
					4*telem.Second,
				)
				expectCut(out[calc.Key()])
				expectCut(timeOf(out, calc.Key()))
				Expect(out[calc.Key()][0].Unmarshal[string]()).To(Equal(words[:4]))
				Expect(out[calc.Key()][1].Unmarshal[string]()).To(Equal(words[4:8]))
				Expect(out[calc.Key()][2].Unmarshal[string]()).To(Equal(words[8:]))
			},
		)
	})
	Describe("Reduced reads of two calculations on one clock", func() {
		const n, limit = 600, 20
		every := func(first, step float64) []float64 {
			var out []float64
			for s := first; s <= n; s += step {
				out = append(out, s)
			}
			return out
		}
		// createBoth returns two calculations on one clock with an output each second:
		// lead, and one that multiplies it by an input with the stamps other. The clock
		// is one of their own when own is true, or else a stored one. With gap, the
		// inputs have two samples each second, and the first input has none for a
		// while, so the clock leaves its stretch and comes back to it.
		createBoth := func(
			ctx SpecContext,
			prefix string,
			own, gap bool,
			other []float64,
		) (lead, second channel.Channel) {
			GinkgoHelper()
			first, next := every(1, 1), every(1, 1)
			if gap {
				first = slices.DeleteFunc(every(1, 0.5), func(s float64) bool {
					return s > 200 && s < 400
				})
				next = every(1.25, 0.5)
			}
			a, _ := create(ctx, prefix+"_a", first, seconds)
			calc := calctestutil.Calculation{
				Handle:     prefix + "_lead",
				Expression: "return " + prefix + "_a * 2",
			}
			if own {
				create(ctx, prefix+"_b", next, tens)
				calc.Expression = "return " + prefix + "_a + " + prefix + "_b"
			} else {
				calc.Primary = new(a.Key())
			}
			lead = MustSucceed(creator.Create(ctx, calc))
			create(ctx, prefix+"_e", other, tens)
			second = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Handle:     prefix + "_second",
				Expression: "return " + lead.Handle + " * " + prefix + "_e",
				Primary:    new(lead.Key()),
			}))
			return lead, second
		}
		readAll := func(
			ctx SpecContext,
			chunk int64,
			reduction telem.Reduction,
			calcs ...channel.Channel,
		) framer.Frame {
			GinkgoHelper()
			cfg := iterator.Config{
				Bounds:    telem.TimeRangeMax,
				ChunkSize: chunk,
				Reduction: reduction,
			}
			for _, ch := range calcs {
				cfg.Keys = append(cfg.Keys, ch.Key())
			}
			iter := MustSucceed(iteratorSvc.Open(ctx, cfg))
			Expect(iter.SeekFirst()).To(BeTrue())
			moved := iter.Next(telem.TimeSpanMax)
			Expect(iter.Error()).To(Succeed())
			Expect(moved).To(BeTrue())
			fr := iter.Value()
			Expect(iter.Close()).To(Succeed())
			return fr
		}
		reduction := telem.Reduction{Variant: telem.LimitReduction{
			Aggregation: telem.AggregationMinMax,
			PointLimit:  limit,
		}}
		// numbersOf returns the alignment of each sample or point of key in fr.
		numbersOf := func(fr framer.Frame, key channel.Key) []telem.Alignment {
			var out []telem.Alignment
			for _, s := range fr.Get(key).Series {
				for i := range uint32(s.Len()) {
					out = append(out, s.Alignment.AddSamples(i*s.Multiple()))
				}
			}
			return out
		}

		DescribeTable("Should start the groups of both at the same alignments",
			func(ctx SpecContext, prefix string, own, gap, together bool) {
				lead, second := createBoth(ctx, prefix, own, gap, every(250.5, 1))
				var first, other framer.Frame
				if together {
					first = readAll(ctx, 0, reduction, lead, second)
					other = first
				} else {
					first = readAll(ctx, 0, reduction, lead)
					other = readAll(ctx, 0, reduction, second)
				}
				points := numbersOf(other, second.Key())
				Expect(len(points)).To(BeNumerically(">", 8))
				Expect(numbersOf(first, lead.Key())).To(ContainElements(points))
			},
			Entry("in one read of a clock of their own",
				"phase_own_one", true, false, true),
			Entry("in two reads of a clock of their own",
				"phase_own_two", true, false, false),
			Entry("in one read of a clock that comes back to a stretch",
				"phase_gap_one", true, true, true),
			Entry("in two reads of a clock that comes back to a stretch",
				"phase_gap_two", true, true, false),
			Entry("in one read of a stored clock",
				"phase_stored_one", false, false, true),
			Entry("in two reads of a stored clock",
				"phase_stored_two", false, false, false),
		)

		DescribeTable("Should give each group of both the times of its samples",
			func(ctx SpecContext, prefix string, own bool, other []float64) {
				lead, second := createBoth(ctx, prefix, own, false, other)
				full := readAll(ctx, 0, telem.Reduction{}, lead)
				numbers := numbersOf(full, lead.Key())
				stamps := make([]telem.TimeStamp, 0, n)
				for _, s := range full.TimeOf(lead.Key()).Series {
					stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
				}
				Expect(stamps).To(HaveLen(n))
				fr := readAll(ctx, 7, reduction, lead, second)
				for _, ch := range []channel.Channel{lead, second} {
					values, times := fr.Get(ch.Key()).Series, fr.TimeOf(ch.Key()).Series
					Expect(times).To(HaveLen(len(values)), ch.Handle)
					for i, s := range values {
						Expect(
							times[i].AlignmentBounds(),
						).To(Equal(s.AlignmentBounds()))
						at := times[i].Unmarshal[telem.TimeStamp]()
						for k := 0; k+1 < len(at); k += 2 {
							start := s.Alignment.AddSamples(uint32(k) * s.Multiple())
							end := start.AddSamples(2 * s.Multiple())
							from, _ := slices.BinarySearch(numbers, start)
							to, _ := slices.BinarySearch(numbers, end)
							if i == len(values)-1 && k == len(at)-2 {
								// The last points take no alignment past the last
								// sample, and can leave some before it.
								to = len(numbers)
							}
							if ch.Key() == second.Key() && i == 0 && k == 0 {
								// The second calculation can start inside its first
								// group.
								Expect(at[0]).To(BeNumerically(">=", stamps[from]))
								Expect(at[1]).To(BeNumerically("<=", stamps[to-1]))
								continue
							}
							Expect(at[k:k+2]).To(Equal([]telem.TimeStamp{
								stamps[from], stamps[to-1],
							}), "%s, group %d of series %d", ch.Handle, k/2, i)
						}
					}
				}
			},
			Entry("when the second starts late on a clock of their own",
				"times_own_late", true, every(250.5, 1)),
			Entry("when the second is behind on a clock of their own",
				"times_own_behind", true, every(1, 0.25)),
			Entry("when the second starts late on a stored clock",
				"times_stored_late", false, every(250.5, 1)),
			Entry("when the second is behind on a stored clock",
				"times_stored_behind", false, every(1, 0.25)),
		)

		It(
			"Should keep the smallest and the largest value where a clock repeats a stamp "+
				"end of a read",
			func(ctx SpecContext) {
				at := make([]float64, 12)
				for i := range at {
					at[i] = 1 + float64(i)/4
				}
				input, clock := create(ctx, "last_a", at, func(s float64) float32 {
					switch s {
					case 3.25:
						return 900
					case 3.5:
						return -900
					}
					return float32(s)
				})
				// A store of an older release can hold a stamp more than once.
				overwrite(
					disk,
					clock,
					stampsAt(at...),
					stampsAt(1, 1.25, 1.5, 1.75, 2, 2.25, 2.5, 2.75, 3, 3, 3, 3),
				)
				create(ctx, "last_b", []float64{1}, tens)
				MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "last_inner",
					Expression: "return last_a + last_b",
					Primary:    new(input.Key()),
				}))
				outer := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Handle:     "last_outer",
					Expression: "return last_a - last_inner",
				}))
				valuesOf := func(fr framer.Frame) (out []float32) {
					for _, s := range fr.Get(outer.Key()).Series {
						out = append(out, s.Unmarshal[float32]()...)
					}
					return out
				}
				boundsOf := func(s telem.MultiSeries) (out []telem.AlignmentBounds) {
					for _, s := range s.Series {
						out = append(out, s.AlignmentBounds())
					}
					return out
				}
				// The inner calculation gives an output for each repeat of the stamp.
				// The outer one reads each beside the last repeat.
				full := readAll(ctx, 0, telem.Reduction{}, outer)
				numbers, values := numbersOf(full, outer.Key()), valuesOf(full)
				Expect(
					values[len(values)-4:],
				).To(Equal([]float32{-9.25, -906.25, 893.75, -10}))
				last := numbers[len(numbers)-1]
				Expect(numbers[len(numbers)-4:]).
					To(Equal([]telem.Alignment{last - 3, last - 2, last - 1, last}))
				for _, chunk := range []int64{0, 3} {
					fr := readAll(
						ctx,
						chunk,
						telem.Reduction{Variant: telem.LimitReduction{
							Aggregation: telem.AggregationMinMax,
							PointLimit:  4,
						}},
						outer,
					)
					Expect(
						valuesOf(fr),
					).To(ContainElements(float32(-906.25), float32(893.75)))
					// Each series has its stamps, also where the group of another holds
					// its numbers.
					clock := channel.Key(fr.Get(outer.Key()).Series[0].Clock)
					Expect(boundsOf(fr.Get(clock))).
						To(Equal(boundsOf(fr.Get(outer.Key()))))
				}
			},
		)
	})
})
