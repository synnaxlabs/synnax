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
	"bytes"
	"fmt"
	"math"
	"os"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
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

// overwrite puts the stamps to in the place of the stamps from in the files of ch.
func overwrite(disk fs.FS, ch channel.Channel, from, to []telem.TimeStamp) {
	GinkgoHelper()
	dir := MustSucceed(disk.Sub("cesium/" + ch.Key().String()))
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
			storage.LayerConfig{TSFS: disk},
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

	// write writes value(s) to data at each stamp of seconds, and the stamps to index.
	write := func(
		ctx SpecContext,
		index, data channel.Channel,
		seconds []float64,
		value func(float64) float32,
	) {
		GinkgoHelper()
		var (
			keys   = []channel.Key{index.Key(), data.Key()}
			values = make([]float32, len(seconds))
		)
		for i, s := range seconds {
			values[i] = value(s)
		}
		w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
			Start:            secs(seconds[0]),
			Keys:             keys,
			EnableAutoCommit: new(true),
			ControlSubject:   testSubject,
		}))
		Expect(w.Write(frame.NewMulti(keys, []telem.Series{
			telem.NewSeries(stampsAt(seconds...)),
			telem.NewSeries(values),
		}))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
	}

	// create creates the channel name and its index name_time, and writes value(s) at
	// each stamp of seconds.
	create := func(
		ctx SpecContext,
		name string,
		seconds []float64,
		value func(float64) float32,
	) (channel.Channel, channel.Channel) {
		GinkgoHelper()
		index := &channel.Channel{
			Name:     name + "_time",
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, index)
		})).To(Succeed())
		data := &channel.Channel{
			Name:       name,
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, data)
		})).To(Succeed())
		write(ctx, *index, *data, seconds, value)
		return *data, *index
	}

	// seconds and tens give a sample the value of its stamp in seconds, or ten times
	// it.
	seconds := func(s float64) float32 { return float32(s) }
	tens := func(s float64) float32 { return float32(10 * s) }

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
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "held",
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
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "loaded",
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
				slow, index := create(ctx, name+"_slow", []float64{2, 5}, tens)
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).
						ChangeDataType(ctx, slow.Key(), telem.Int32T)
				})).To(Succeed())
				keys := []channel.Key{index.Key(), slow.Key()}
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:            secs(8),
					Keys:             keys,
					EnableAutoCommit: new(true),
					ControlSubject:   testSubject,
				}))
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeries(stampsAt(8, 9)),
					telem.NewSeriesV[int32](80, 90),
				}))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       name,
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

		// nested creates prefix_fast, prefix_slow, prefix_scaled as twice prefix_slow,
		// and returns prefix as prefix_fast + prefix_scaled, a calculation that joins a
		// calculated input other than its primary.
		nested := func(ctx SpecContext, prefix string) channel.Channel {
			GinkgoHelper()
			create(ctx, prefix+"_fast", span(1, 10), seconds)
			create(ctx, prefix+"_slow", []float64{2, 5, 8}, tens)
			MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       prefix + "_scaled",
				Expression: "return " + prefix + "_slow * 2",
			}))
			return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       prefix,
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
				Name:       "same_scaled",
				Expression: "return same_fast * 2",
			}))
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "same",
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

		DescribeTable("Should give each stamp of an index once to a calculation of it "+
			"beside a join that holds stamps across a gap",
			func(ctx SpecContext, prefix string, joinFirst bool) {
				fast, index := create(ctx, prefix+"_fast", span(1, 4), seconds)
				write(ctx, index, fast, span(11, 14), seconds)
				create(ctx, prefix+"_slow", []float64{0.5, 10.5}, tens)
				joined := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       prefix + "_joined",
					Expression: "return " + prefix + "_fast + " + prefix + "_slow",
					Primary:    new(fast.Key()),
				}))
				ticks := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       prefix + "_ticks",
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
			fast, index := create(ctx, "fall_fast", span(1, 4), seconds)
			// A writer of today refuses stamps that fall, but a store of an older
			// release can hold them. The next domain starts inside the fall.
			overwrite(disk, index, stampsAt(1, 2, 3, 4), stampsAt(1, 30, 31, 4))
			write(ctx, index, fast, span(20, 23), seconds)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "fall",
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
				_, index := create(ctx, name+"_slow", []float64{1, 2, 3, 4, 9}, tens)
				overwrite(disk, index, stampsAt(1, 2, 3, 4, 9), stampsAt(1, 5, 4, 5, 9))
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       name + "_sum",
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
				fast, index := create(ctx, name, span(1, 10), func(s float64) float32 {
					return float32(1000 * s)
				})
				create(ctx, name+"_slow", []float64{1, 5, 8}, tens)
				overwrite(
					disk,
					index,
					stampsAt(span(1, 10)...),
					stampsAt(1, 7, 2, 3, 4, 5, 6, 8, 9, 10),
				)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       name + "_sum",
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
			"not on another channel of its index", func(ctx SpecContext) {
			create(ctx, "base_fast", span(1, 10), seconds)
			// base_other comes first on the index, and its last sample before 9 s lies
			// after the last sample of base_slow.
			other, index := create(ctx, "base_other", []float64{1}, seconds)
			slow := &channel.Channel{
				Name:       "base_slow",
				DataType:   telem.Float32T,
				LocalIndex: index.LocalKey,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, slow)
			})).To(Succeed())
			write(ctx, index, *slow, []float64{2, 5, 8}, tens)
			late := make([]float64, 17)
			for i := range late {
				late[i] = 8.05 + float64(i)*0.05
			}
			write(ctx, index, other, late, seconds)
			lead := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "base_lead",
				Expression: "return base_other",
			}))
			MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "base_scaled",
				Expression: "return base_slow * 2",
			}))
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "base",
				Expression: "return base_fast + base_scaled",
			}))
			out := read(ctx, iterator.Config{
				Keys:   []channel.Key{lead.Key(), calc.Key()},
				Bounds: telem.TimeRange{Start: secs(9), End: telem.TimeStampMax},
			}, iterator.AutoSpan)
			Expect(values(out[calc.Key()])).To(Equal([]float32{169, 170}))
		})

		It("Should look back a held calculated input that reads an index", func(
			ctx SpecContext,
		) {
			create(ctx, "stamped_fast", span(1, 10), seconds)
			create(ctx, "stamped_slow", []float64{2, 5, 8}, tens)
			MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "stamped_secs",
				Expression: "return f32(stamped_slow_time) / 1000000000.0",
			}))
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "stamped",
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
				slow, slowIndex := create(ctx, "gap_slow", span(1, 5), tens)
				write(ctx, slowIndex, slow, span(20, 24), tens)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "gap",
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
				create(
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
					Name:       prefix,
					Expression: "return " + prefix + "_fast + " + prefix + "_slow",
				}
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
				fast, index := create(ctx, prefix+"_fast", primary, seconds)
				for _, start := range []float64{11, 21, 31} {
					write(ctx, index, fast, span(start, start+3), seconds)
					primary = append(primary, span(start, start+3)...)
				}
				create(ctx, prefix+"_slow", []float64{0.5, 10.5, 20.5, 30.5}, tens)
				double := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       prefix + "_double",
					Expression: "return " + prefix + "_fast * 2",
				}))
				calc := calctestutil.Calculation{
					Name:       prefix,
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
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "latest",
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
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "seek_max",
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
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "latest_quiet",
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

		// windowed creates the calculation name, the average of input over windows of
		// 4 s, which gives a value only at the end of a window and at the last sample.
		windowed := func(ctx SpecContext, name, input string) channel.Key {
			GinkgoHelper()
			return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       name,
				Expression: "return " + input,
				Operations: []calculation.Operation{{
					Variant: calculation.AvgOperation{Window: calculation.Window{
						Duration: new(4 * telem.Second),
					}},
				}},
			})).Key()
		}
		// averages returns what windowed gives at each of ends, in seconds, for an
		// input that starts at 1 s and has the value of its second.
		averages := func(ends ...int) []float32 {
			out := make([]float32, len(ends))
			for i, end := range ends {
				out[i] = float32(max(1, end-end%4)+end) / 2
			}
			return out
		}

		It("Should give each calculation of a latest read a chunk of its own rate",
			func(ctx SpecContext) {
				create(ctx, "latest_rate_fast", span(1, 40), seconds)
				create(ctx, "latest_rate_slow", []float64{10, 20, 30, 40}, seconds)
				keys := make([]channel.Key, 2)
				for i, name := range []string{"latest_rate_fast", "latest_rate_slow"} {
					keys[i] = MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name: name + "_double", Expression: "return " + name + " * 2",
					})).Key()
				}
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys: keys, Bounds: telem.TimeRangeMax, ChunkSize: 2,
				}))
				Expect(iter.SeekLast()).To(BeTrue())
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				Expect(values(iter.Value().Get(keys[0]).Series)).
					To(Equal([]float32{78, 80}))
				Expect(values(iter.Value().Get(keys[1]).Series)).
					To(Equal([]float32{60, 80}))
				Expect(iter.Close()).To(Succeed())
			})

		It("Should give a latest read its stamps in the order of its values after a "+
			"write of older samples", func(ctx SpecContext) {
			data, index := create(ctx, "latest_older", span(11, 20), seconds)
			write(ctx, index, data, span(1, 10), seconds)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name: "latest_older_double", Expression: "return latest_older * 2",
			})).Key()
			iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
				Keys: []channel.Key{calc}, Bounds: telem.TimeRangeMax, ChunkSize: 20,
			}))
			Expect(iter.SeekLast()).To(BeTrue())
			Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
			// Both keep the order of the series, so a stamp and its value share a
			// position.
			Expect(stamps(stampsOf(iter.Value(), calc).Series)).
				To(Equal(stampsAt(span(1, 20)...)))
			Expect(values(iter.Value().Get(calc).Series)).To(Equal([]float32{
				2, 4, 6, 8, 10, 12, 14, 16, 18, 20,
				22, 24, 26, 28, 30, 32, 34, 36, 38, 40,
			}))
			Expect(iter.Close()).To(Succeed())
		})

		It("Should give a latest read of a windowed average a full chunk",
			func(ctx SpecContext) {
				create(ctx, "latest_window_in", span(1, 40), seconds)
				calc := windowed(ctx, "latest_window", "latest_window_in")
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:      []channel.Key{calc},
					Bounds:    telem.TimeRangeMax,
					ChunkSize: 5,
				}))
				Expect(iter.SeekLast()).To(BeTrue())
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				Expect(values(iter.Value().Get(calc).Series)).
					To(Equal(averages(27, 31, 35, 39, 40)))
				Expect(stamps(stampsOf(iter.Value(), calc).Series)).
					To(Equal(stampsAt(27, 31, 35, 39, 40)))
				Expect(iter.Close()).To(Succeed())
			})

		It("Should give each calculation of a latest read its newest value",
			func(ctx SpecContext) {
				create(ctx, "latest_two_fast", span(1, 40), seconds)
				dense := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name: "latest_two_dense", Expression: "return latest_two_fast * 2",
				}))
				sparse := windowed(ctx, "latest_two_sparse", "latest_two_fast")
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:      []channel.Key{dense.Key(), sparse},
					Bounds:    telem.TimeRangeMax,
					ChunkSize: 1,
				}))
				Expect(iter.SeekLast()).To(BeTrue())
				Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
				Expect(values(iter.Value().Get(dense.Key()).Series)).
					To(Equal([]float32{80}))
				Expect(values(iter.Value().Get(sparse).Series)).
					To(Equal([]float32{40}))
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
					Name:       name,
					Expression: "return " + expression,
					Operations: operations,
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

			// timesOf returns the stamp of each sample of key in fr.
			timesOf := func(fr frame.Frame, key channel.Key) []telem.TimeStamp {
				GinkgoHelper()
				var times []telem.Series
				for i, k := range fr.RawKeys() {
					if k == key && !fr.ShouldExcludeRaw(i) {
						times = append(times, MustBeOk(fr.Time(i)))
					}
				}
				return stamps(times)
			}

			It("Should give no value for an input with no sample, and none for a "+
				"calculation of it", func(ctx SpecContext) {
				create(ctx, "never_fast", span(1, 40), seconds)
				index := channel.Channel{
					Name: "never_slow_time", DataType: telem.TimestampT, IsIndex: true,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, &index)
				slow := channel.Channel{
					Name:       "never_slow",
					DataType:   telem.Float32T,
					LocalIndex: index.LocalKey,
				}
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
					primary, _ := create(ctx, "stopped_primary", span(1, 6), seconds)
					create(ctx, "stopped_other", span(1, 40), tens)
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       "stopped",
						Expression: "return stopped_primary + stopped_other",
						Primary:    new(primary.Key()),
					})).Key()
					iter := open(ctx, 2, calc)
					Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
					Expect(
						values(iter.Value().Get(calc).Series),
					).To(Equal([]float32{55, 66}))
					Expect(iter.Close()).To(Succeed())
				},
			)

			DescribeTable(
				"Should give the values their stamps in order, and each stamp once, when "+
					"the read also asks for their clock",
				func(
					ctx SpecContext,
					name string,
					last float64,
					chunkSize int64,
					want []float32,
					at, sent []float64,
				) {
					_, index := create(ctx, name+"_in", span(1, last), seconds)
					calc := windowed(ctx, name, name+"_in")
					iter := open(ctx, chunkSize, calc, index.Key())
					Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
					Expect(values(iter.Value().Get(calc).Series)).To(Equal(want))
					Expect(timesOf(iter.Value(), calc)).To(Equal(stampsAt(at...)))
					Expect(stamps(iter.Value().Get(index.Key()).Series)).
						To(ConsistOf(stampsAt(sent...)))
					Expect(iter.Close()).To(Succeed())
				},
				Entry(
					"and some values are before the newest stamps",
					"clock_apart",
					40.0,
					int64(5),
					averages(27, 31, 35, 39, 40),
					[]float64{27, 31, 35, 39, 40},
					[]float64{27, 31, 35, 36, 37, 38, 39, 40},
				),
				Entry(
					"and the values are among the newest stamps",
					"clock_among",
					8.0,
					int64(2),
					averages(7, 8),
					span(7, 8),
					span(7, 8),
				),
			)

			It("Should give all the values of one stamp together, past the chunk size",
				func(ctx SpecContext) {
					// A store of an older release can hold a stamp more than once.
					_, index := create(ctx, "equal_in", span(1, 7), seconds)
					overwrite(
						disk,
						index,
						stampsAt(span(1, 7)...),
						stampsAt(1, 2, 3, 4, 5, 5, 5),
					)
					calc := calculate(ctx, "equal", "equal_in * 2")
					iter := open(ctx, 2, calc)
					Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
					Expect(values(iter.Value().Get(calc).Series)).
						To(Equal([]float32{10, 12, 14}))
					Expect(iter.Prev(iterator.AutoSpan)).To(BeTrue())
					Expect(values(iter.Value().Get(calc).Series)).
						To(Equal([]float32{6, 8}))
					Expect(iter.Close()).To(Succeed())
				},
			)

			It("Should give no more values than the chunk size of a calculation that "+
				"reads a running average", func(ctx SpecContext) {
				fast, _ := create(ctx, "capped_fast", span(1, 40), seconds)
				create(ctx, "capped_slow", span(1, 3), tens)
				calculate(ctx, "capped_average", "capped_slow",
					calculation.Operation{Variant: calculation.AvgOperation{}})
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "capped",
					Expression: "return capped_fast + capped_slow + capped_average",
					Primary:    new(fast.Key()),
				})).Key()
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
					data, index := create(ctx, name+"_in", span(1, 40), seconds)
					if text {
						keys := channel.Keys{index.Key(), data.Key()}
						w := MustSucceed(
							node.Framer.OpenWriter(ctx, framer.WriterConfig{
								Start:          41 * telem.SecondTS,
								Keys:           keys,
								ControlSubject: testSubject,
								DataTypes: map[channel.Key]telem.DataType{
									data.Key(): telem.StringT,
								},
							}),
						)
						MustSucceed(w.Write(frame.NewMulti(keys, []telem.Series{
							telem.NewSeriesSecondsTSV(41, 42),
							telem.NewSeriesV("a", "b"),
						})))
						Expect(w.Close()).To(Succeed())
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
							Window: calculation.Window{Duration: new(4 * telem.Second)},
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
					_, index := create(ctx, "walk_fast", span(1, 12), seconds)
					dense := calculate(ctx, "walk_dense", "walk_fast * 2")
					sparse := windowed(ctx, "walk_sparse", "walk_fast")
					iter := open(ctx, 3, dense, sparse)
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
						sent := stamps(iter.Value().Get(index.Key()).Series)
						slices.Sort(sent)
						Expect(slices.Compact(slices.Clone(sent))).To(Equal(sent))
					}
					Expect(got[dense]).To(Equal(
						[]float32{2, 4, 6, 8, 10, 12, 14, 16, 18, 20, 22, 24},
					))
					Expect(at[dense]).To(Equal(stampsAt(span(1, 12)...)))
					Expect(at[sparse]).To(ContainElements(stampsAt(3, 7, 11, 12)))
					ends := make([]int, len(at[sparse]))
					for n, stamp := range at[sparse] {
						ends[n] = int(stamp / telem.SecondTS)
						if n > 0 {
							Expect(ends[n]).To(BeNumerically(">", ends[n-1]))
						}
					}
					Expect(got[sparse]).To(Equal(averages(ends...)))
					Expect(iter.Close()).To(Succeed())
				},
			)

			It("Should go on from the position of each calculation, until a seek", func(
				ctx SpecContext,
			) {
				create(ctx, "position_fast", span(1, 12), seconds)
				dense := calculate(ctx, "position_dense", "position_fast * 2")
				sparse := windowed(ctx, "position_sparse", "position_fast")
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
					averages(11, 12),
				)
				expect(
					iter.Prev(iterator.AutoSpan),
					[]float32{18, 20},
					averages(8, 9),
				)
				expect(iter.Prev(telem.Second), []float32{16}, averages(7))
				expect(iter.Next(2*telem.Second), []float32{18, 20}, averages(8, 9))
				Expect(iter.SeekFirst()).To(BeTrue())
				expect(iter.Next(2*telem.Second), []float32{2, 4}, averages(2))
				Expect(iter.Close()).To(Succeed())
			})

			It("Should give a running average the same values alone and beside a "+
				"sparse calculation", func(ctx SpecContext) {
				create(ctx, "average_fast", span(1, 40), seconds)
				average := calculate(ctx, "average_average", "average_fast",
					calculation.Operation{Variant: calculation.AvgOperation{}})
				sparse := windowed(ctx, "average_sparse", "average_fast")
				walk := func(keys ...channel.Key) [][]float32 {
					GinkgoHelper()
					iter := open(ctx, 4, keys...)
					got := make([][]float32, 0, 3)
					for _, step := range []func(telem.TimeSpan) bool{
						iter.Prev, iter.Prev, iter.Next,
					} {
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
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       name,
					Expression: "return " + name + "_fast + " + name + "_slow",
					Operations: []calculation.Operation{{
						Variant: calculation.AvgOperation{Window: calculation.Window{
							Duration: new(4 * telem.Second),
						}},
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
				create(ctx, "prev_none_slow", []float64{5}, tens)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "prev_none",
					Expression: "return prev_none_fast + prev_none_slow",
				})).Key()
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{calc},
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekLast()).To(BeTrue())
				back := make([][]float32, 0, 5)
				for iter.Prev(2 * telem.Second) {
					back = append(back, values(iter.Value().Get(calc).Series))
				}
				Expect(back).To(HaveExactElements(
					Equal([]float32{59, 60}),
					Equal([]float32{57, 58}),
					Equal([]float32{55, 56}),
					BeEmpty(),
					BeEmpty(),
				))
				Expect(iter.Close()).To(Succeed())
			})

		It("Should hold a sample from one day before the read start", func(
			ctx SpecContext,
		) {
			const day = 86_400
			create(ctx, "day_fast", span(day+1, day+5), seconds)
			create(ctx, "day_slow", []float64{1}, tens)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "day",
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
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "limited",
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
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "prev",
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
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "fixed",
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
				slow, slowIndex := create(ctx, "beside_slow", []float64{2, 5, 8}, tens)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "beside",
					Expression: "return beside_fast + beside_slow",
				}))
				plain := read(ctx, iterator.Config{
					Keys: []channel.Key{slow.Key(), slowIndex.Key()},
				}, iterator.AutoSpan)
				both := read(ctx, iterator.Config{
					Keys: []channel.Key{calc.Key(), slow.Key(), slowIndex.Key()},
				}, iterator.AutoSpan)
				Expect(values(both[slow.Key()])).To(Equal(values(plain[slow.Key()])))
				Expect(stamps(both[slowIndex.Key()])).
					To(Equal(stamps(plain[slowIndex.Key()])))
				Expect(values(both[calc.Key()])).To(HaveLen(9))
			},
		)

		It("Should give an input index read beside its calculation its own stamps",
			func(ctx SpecContext) {
				_, fastIndex := create(ctx, "own_fast", span(1, 10), seconds)
				create(ctx, "own_slow", []float64{2, 5, 8}, tens)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "own",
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
				fast, fastIndex := create(ctx, "back_fast", span(1, 12), seconds)
				create(ctx, "back_slow", []float64{1, 3, 5, 7, 9, 11}, tens)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "back",
					Expression: "return back_fast + back_slow",
				}))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{calc.Key(), fast.Key(), fastIndex.Key()},
					Bounds: telem.TimeRangeMax,
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(4 * telem.Second)).To(BeTrue())
				Expect(iter.Next(4 * telem.Second)).To(BeTrue())
				Expect(iter.Prev(4 * telem.Second)).To(BeTrue())
				Expect(stamps(iter.Value().Get(fastIndex.Key()).Series)).
					To(Equal(stampsAt(1, 2, 3, 4)))
				Expect(stamps(stampsOf(iter.Value(), calc.Key()).Series)).
					To(Equal(stampsAt(1, 2, 3, 4)))
				Expect(iter.Close()).To(Succeed())
			},
		)

		It(
			"Should read back from the end after a Next past the end, as a stored read does",
			func(ctx SpecContext) {
				fast, fastIndex := create(ctx, "end_fast", span(1, 12), seconds)
				create(ctx, "end_slow", []float64{1, 3, 5, 7, 9, 11}, tens)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "end_back",
					Expression: "return end_fast + end_slow",
				}))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{calc.Key(), fast.Key(), fastIndex.Key()},
					Bounds: telem.TimeRange{Start: secs(1), End: secs(9)},
				}))
				Expect(iter.SeekFirst()).To(BeTrue())
				Expect(iter.Next(4 * telem.Second)).To(BeTrue())
				Expect(iter.Next(4 * telem.Second)).To(BeTrue())
				Expect(iter.Next(4 * telem.Second)).To(BeFalse())
				Expect(iter.Prev(4 * telem.Second)).To(BeTrue())
				Expect(stamps(iter.Value().Get(fastIndex.Key()).Series)).
					To(Equal(stampsAt(5, 6, 7, 8)))
				Expect(stamps(stampsOf(iter.Value(), calc.Key()).Series)).
					To(Equal(stampsAt(5, 6, 7, 8)))
				Expect(iter.Close()).To(Succeed())
			},
		)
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
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       prefix,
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
						Window: calculation.Window{Duration: new(4 * telem.Second)},
					},
				}}
				doubled := calctestutil.Calculation{
					Name:       prefix + "_doubled",
					Expression: "return " + prefix + "_in * 2",
				}
				nested := calctestutil.Calculation{
					Name:       prefix,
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
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "running",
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

		It("Should start a derivative at the start of the read", func(
			ctx SpecContext,
		) {
			create(ctx, "slope_fast", span(1, 10), tens)
			create(ctx, "slope_slow", span(1, 10), func(float64) float32 { return 0 })
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "slope",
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
				fast, fastIndex := create(ctx, name+"_fast", span(1, 12), seconds)
				create(ctx, name+"_slow", []float64{1, 3, 5, 7, 9, 11}, tens)
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       name,
					Expression: "return " + name + "_fast + " + name + "_slow",
				}))
				iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
					Keys:   []channel.Key{calc.Key(), fast.Key(), fastIndex.Key()},
					Bounds: telem.TimeRange{Start: secs(2), End: secs(9)},
				}))
				seek(iter)
				Expect(move(iter)).To(BeTrue())
				Expect(stamps(iter.Value().Get(fastIndex.Key()).Series)).To(Equal(want))
				Expect(
					stamps(stampsOf(iter.Value(), calc.Key()).Series),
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

	Describe("Inputs", func() {
		It("Should read an input that a calculation names twice", func(
			ctx SpecContext,
		) {
			create(ctx, "twice", span(1, 10), seconds)
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       "twice_sum",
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

		It("Should read inputs of one index beside that index", func(
			ctx SpecContext,
		) {
			index := &channel.Channel{
				Name:     "shared_time",
				DataType: telem.TimestampT,
				IsIndex:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).Create(ctx, index)
			})).To(Succeed())
			data := []channel.Channel{
				{
					Name:       "shared_a",
					DataType:   telem.Float32T,
					LocalIndex: index.LocalKey,
				},
				{
					Name:       "shared_b",
					DataType:   telem.Float32T,
					LocalIndex: index.LocalKey,
				},
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, &data)
			})).To(Succeed())
			keys := []channel.Key{index.Key(), data[0].Key(), data[1].Key()}
			w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
				Start:            secs(1),
				Keys:             keys,
				EnableAutoCommit: new(true),
				ControlSubject:   testSubject,
			}))
			Expect(w.Write(frame.NewMulti(keys, []telem.Series{
				telem.NewSeries(stampsAt(1, 2, 3)),
				telem.NewSeriesV[float32](1, 2, 3),
				telem.NewSeriesV[float32](10, 20, 30),
			}))).To(BeTrue())
			Expect(w.Close()).To(Succeed())
			calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name: "shared_sum",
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
		})
	})

	Describe("Valid", func() {
		DescribeTable("Should hold no valid data after a seek",
			func(ctx SpecContext, prefix string, calculated bool) {
				fast, fastIndex := create(ctx, prefix+"_fast", span(1, 12), seconds)
				create(ctx, prefix+"_slow", []float64{1, 3, 5, 7, 9, 11}, tens)
				keys := []channel.Key{fast.Key(), fastIndex.Key()}
				if calculated {
					calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
						Name:       prefix,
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
					Name:       "cut_fixed",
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
				index := &channel.Channel{
					Name:     "cut_text_in_time",
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, index)
				})).To(Succeed())
				data := &channel.Channel{
					Name:       "cut_text_in",
					DataType:   telem.StringT,
					LocalIndex: index.LocalKey,
				}
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, data)
				})).To(Succeed())
				// Samples grow in length, so a cut counts bytes sample by sample.
				words := []string{
					"a", "bb", "ccc", "dddd", "eeeee",
					"f", "gg", "hhh", "iiii", "jjjjj",
				}
				keys := []channel.Key{index.Key(), data.Key()}
				w := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Start:            secs(1),
					Keys:             keys,
					EnableAutoCommit: new(true),
					ControlSubject:   testSubject,
				}))
				Expect(w.Write(frame.NewMulti(keys, []telem.Series{
					telem.NewSeries(stampsAt(span(1, 10)...)),
					telem.NewSeries(words),
				}))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       "cut_text",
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
})
