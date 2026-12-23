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
	"cmp"
	"context"
	"slices"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Channels with no index", func() {
	var (
		fsys fs.FS
		db   *testDB
		// clockKeys counts the clock keys that storage leased.
		clockKeys atomic.Uint32
	)
	BeforeEach(func(ctx SpecContext) {
		fsys = fs.NewMem()
		// The clock keys that storage leases name no channel.
		db = openTestDB(ctx, fsys, cesium.WithClockKeys(
			func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
				keys := make([]cesium.ChannelKey, n)
				for i := range keys {
					keys[i] = uint32(channel.NewKey(
						1,
						channel.LocalKey(1_000_000+clockKeys.Add(1)),
					))
				}
				return keys, nil
			},
		))
		db.SetRecordedClocks(nil)
	})
	data := func(ctx SpecContext) channel.Key {
		GinkgoHelper()
		key := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
			Key:      key,
			DataType: telem.Int64T,
		})).To(Succeed())
		return channel.Key(key)
	}
	open := func(ctx SpecContext, cfg writer.Config) (*writer.Writer, error) {
		if cfg.ControlSubject.Key == "" {
			cfg.ControlSubject = testSubject
		}
		cfg.EnableAutoCommit = new(false)
		cfg.Sync = new(true)
		return db.svc.Open(context.WithoutCancel(ctx), cfg)
	}
	mustOpen := func(ctx SpecContext, cfg writer.Config) *writer.Writer {
		GinkgoHelper()
		w := MustSucceed(open(ctx, cfg))
		DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
		return w
	}
	// timed returns the frame of the samples of key, at the seconds of stamps, with the
	// stamps under clock.
	timed := func(
		clock, key channel.Key,
		stamps []telem.TimeStamp,
		samples ...int64,
	) frame.Frame {
		return frame.NewMulti(
			channel.Keys{clock, key},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(stamps...),
				telem.NewSeries(samples),
			},
		)
	}
	seconds := func(s ...telem.TimeStamp) []telem.TimeStamp { return s }
	// read returns the samples of key, and the clock of each of its series.
	read := func(ctx SpecContext, key channel.Key) ([]int64, []uint32) {
		GinkgoHelper()
		series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(key))).
			Get(uint32(key)).Series
		var (
			samples = make([]int64, 0, len(series))
			clocks  = make([]uint32, 0, len(series))
		)
		for _, s := range series {
			samples = append(samples, s.Unmarshal[int64]()...)
			clocks = append(clocks, s.Clock)
		}
		return samples, clocks
	}
	setAuthority := func(w *writer.Writer, auth control.Authority) {
		GinkgoHelper()
		Expect(w.SetAuthority(writer.Config{
			Authorities: []control.Authority{auth},
		})).To(Succeed())
	}
	commit := func(w *writer.Writer) {
		GinkgoHelper()
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
	}

	// restarted returns the series of key that a DB opened on a copy of the files
	// reads, as a restart does.
	restarted := func(ctx SpecContext, key channel.Key) []telem.Series {
		GinkgoHelper()
		image := fs.NewMem()
		Expect(fs.CopyDir(fsys, image, "")).To(Succeed())
		probe := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(image),
			cesium.WithIdentity(db.Identity().DB),
			cesium.WithLogFileSize(logFileSize),
		))
		stop := StartRun(probe.Run)
		fr := MustSucceed(probe.Read(ctx, telem.TimeRangeMax, uint32(key)))
		stop()
		Expect(probe.Close(ctx)).To(Succeed())
		return fr.Get(uint32(key)).Series
	}

	It("Should write a channel with no index on the clock that storage picks", func(
		ctx SpecContext,
	) {
		k := data(ctx)
		w := mustOpen(ctx, writer.Config{Keys: channel.Keys{k}, Start: telem.SecondTS})
		Expect(w.Clocks).To(HaveKey(k))
		clock := w.Clocks[k]
		Expect(clock).ToNot(BeZero())
		Expect(w.Write(timed(clock, k, seconds(1, 2), 10, 20))).To(BeTrue())
		commit(w)
		samples, clocks := read(ctx, k)
		Expect(samples).To(Equal([]int64{10, 20}))
		Expect(clocks).To(Equal([]uint32{uint32(clock)}))
	})

	It("Should keep the samples of a channel with no index across a reopen", func(
		ctx SpecContext,
	) {
		k := data(ctx)
		w := MustSucceed(open(ctx, writer.Config{
			Keys:  channel.Keys{k},
			Start: telem.SecondTS,
		}))
		clock := w.Clocks[k]
		Expect(w.Write(timed(clock, k, seconds(1, 2), 10, 20))).To(BeTrue())
		commit(w)
		Expect(w.Close()).To(Succeed())
		series := restarted(ctx, k)
		Expect(series).To(HaveLen(1))
		Expect(series[0].Unmarshal[int64]()).To(Equal([]int64{10, 20}))
		Expect(series[0].Clock).To(Equal(uint32(clock)))
	})

	DescribeTable("Should end the domain of a picked clock, so that late data lands",
		func(ctx SpecContext, groups int) {
			keys := make(channel.Keys, groups)
			cfg := writer.Config{Start: 10 * telem.SecondTS}
			for i := range keys {
				keys[i] = data(ctx)
				cfg.TimeGroups = append(cfg.TimeGroups, channel.Keys{keys[i]})
			}
			cfg.Keys = keys
			w := mustOpen(ctx, cfg)
			key := keys[0]
			clock := w.Clocks[key]
			Expect(w.Write(timed(clock, key, seconds(10, 11), 10, 11))).To(BeTrue())
			commit(w)
			Expect(w.EndDomain(channel.Keys{clock})).To(BeTrue())
			Expect(w.Write(timed(clock, key, seconds(20, 21), 20, 21))).To(BeTrue())
			commit(w)
			fill := MustSucceed(open(ctx, writer.Config{
				ControlSubject: control.Subject{Key: "fill", Name: "fill"},
				Keys:           channel.Keys{key},
				Start:          12 * telem.SecondTS,
				Mode:           writer.ModePersistOnly,
			}))
			late := timed(fill.Clocks[key], key, seconds(12, 13), 12, 13)
			Expect(fill.Write(late)).To(BeTrue())
			commit(fill)
			Expect(fill.Close()).To(Succeed())
			samples, _ := read(ctx, key)
			Expect(samples).To(Equal([]int64{10, 11, 12, 13, 20, 21}))
		},
		Entry("with one time group", 1),
		Entry("with two time groups", 2),
	)

	It("Should keep the domain of a picked clock while another session controls the "+
		"channel", func(ctx SpecContext) {
		k := data(ctx)
		low := mustOpen(ctx, writer.Config{
			ControlSubject: control.Subject{Key: "low", Name: "low"},
			Authorities:    []control.Authority{10},
			Keys:           channel.Keys{k},
			Start:          10 * telem.SecondTS,
		})
		clock := low.Clocks[k]
		Expect(low.Write(timed(clock, k, seconds(10, 11), 10, 11))).To(BeTrue())
		commit(low)
		high := MustSucceed(open(ctx, writer.Config{
			ControlSubject: control.Subject{Key: "high", Name: "high"},
			Authorities:    []control.Authority{control.AuthorityAbsolute},
			Keys:           channel.Keys{k},
			Start:          12 * telem.SecondTS,
		}))
		Expect(low.EndDomain(channel.Keys{clock})).To(BeFalse())
		Expect(high.Close()).To(Succeed())
		Expect(low.Write(timed(clock, k, seconds(20, 21), 20, 21))).To(BeTrue())
		commit(low)
		samples, _ := read(ctx, k)
		Expect(samples).To(Equal([]int64{10, 11, 20, 21}))
		series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(k))).
			Get(uint32(k)).Series
		Expect(series[len(series)-1].Alignment.DomainIndex()).
			To(Equal(series[0].Alignment.DomainIndex()))
	})

	Describe("NewTimedStream", func() {
		It("Should return the clock that storage picked for each channel with no "+
			"index", func(ctx SpecContext) {
			idx := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      idx,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			indexed := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      indexed,
				Index:    idx,
				DataType: telem.Int64T,
			})).To(Succeed())
			k := data(ctx)
			w, picked := MustSucceed2(db.svc.NewTimedStream(ctx, writer.Config{
				ControlSubject: testSubject,
				Keys: channel.Keys{
					channel.Key(idx),
					channel.Key(indexed),
					k,
				},
				Start: telem.SecondTS,
				Sync:  new(true),
			}))
			Expect(picked).To(HaveLen(1))
			Expect(picked).To(HaveKey(k))
			Expect(picked[k]).ToNot(BeElementOf(
				channel.Key(0),
				k,
				channel.Key(idx),
			))
			sCtx, cancel := signal.Isolated()
			defer cancel()
			in, _ := confluencetestutil.Attach(w, 1)
			w.Flow(sCtx, confluence.CloseOutputInletsOnExit())
			in.Close()
			Expect(sCtx.Wait()).To(Succeed())
		})

		It("Should return no clocks when the stream does not open", func(
			ctx SpecContext,
		) {
			Expect(db.svc.NewTimedStream(ctx, writer.Config{
				ControlSubject: testSubject,
				Start:          telem.SecondTS,
			})).Error().To(MatchError(validate.ErrValidation))
		})
	})

	It("Should refuse a write of a channel with no index that holds no time", func(
		ctx SpecContext,
	) {
		k := data(ctx)
		w := MustSucceed(open(ctx, writer.Config{
			Keys:  channel.Keys{k},
			Start: telem.SecondTS,
		}))
		noTime := SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("has no index channel")),
		)
		Expect(w.Write(frame.NewUnary(k, telem.NewSeriesV[int64](1)))).Error().
			To(noTime)
		Expect(w.Close()).To(noTime)
	})

	It("Should store a frame that holds some of the channels of a writer with no time "+
		"groups", func(ctx SpecContext) {
		a, b := data(ctx), data(ctx)
		w := mustOpen(ctx, writer.Config{
			Keys:  channel.Keys{a, b},
			Start: telem.SecondTS,
		})
		clock := w.Clocks[a]
		Expect(w.Clocks[b]).To(Equal(clock))
		Expect(w.Write(timed(clock, a, seconds(1, 2), 10, 20))).To(BeTrue())
		Expect(w.Write(timed(clock, b, seconds(3), 30))).To(BeTrue())
		commit(w)
		samples, _ := read(ctx, a)
		Expect(samples).To(Equal([]int64{10, 20}))
		samples, _ = read(ctx, b)
		Expect(samples).To(Equal([]int64{30}))
	})

	It("Should give each time group of channels with no index its own clock", func(
		ctx SpecContext,
	) {
		a, b, c := data(ctx), data(ctx), data(ctx)
		w := mustOpen(ctx, writer.Config{
			Keys:       channel.Keys{a, b, c},
			Start:      telem.SecondTS,
			TimeGroups: []channel.Keys{{a, b}, {c}},
		})
		clocks := w.Clocks
		Expect(clocks[a]).To(Equal(clocks[b]))
		Expect(clocks[c]).ToNot(Equal(clocks[a]))
		Expect(w.Write(frame.NewMulti(
			channel.Keys{clocks[a], a, b},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(1),
				telem.NewSeriesV[int64](1),
				telem.NewSeriesV[int64](2),
			},
		))).To(BeTrue())
		Expect(w.Write(timed(clocks[c], c, seconds(3), 3))).To(BeTrue())
		commit(w)
		bSamples, _ := read(ctx, b)
		Expect(bSamples).To(Equal([]int64{2}))
		samples, cClocks := read(ctx, c)
		Expect(samples).To(Equal([]int64{3}))
		Expect(cClocks).To(Equal([]uint32{uint32(clocks[c])}))
	})

	It("Should refuse a writer that leaves a channel with no index out of its time "+
		"groups", func(ctx SpecContext) {
		a, b := data(ctx), data(ctx)
		Expect(open(ctx, writer.Config{
			Keys:       channel.Keys{a, b},
			Start:      telem.SecondTS,
			TimeGroups: []channel.Keys{{a}},
		})).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("time_groups: ")),
			MatchError(
				ContainSubstring("has no index channel and is in no time group"),
			),
		))
	})

	It("Should store a channel with an index that is in no time group on its index",
		func(ctx SpecContext) {
			idx := channel.Key(GenerateChannelKey())
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      uint32(idx),
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			on := channel.Key(GenerateChannelKey())
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      uint32(on),
				Index:    uint32(idx),
				DataType: telem.Int64T,
			})).To(Succeed())
			a := data(ctx)
			w := mustOpen(ctx, writer.Config{
				Keys:       channel.Keys{a, idx, on},
				Start:      telem.SecondTS,
				TimeGroups: []channel.Keys{{a}},
			})
			Expect(w.Write(timed(idx, on, seconds(2), 5))).To(BeTrue())
			Expect(w.Write(timed(w.Clocks[a], a, seconds(3), 6))).
				To(BeTrue())
			commit(w)
			samples, clocks := read(ctx, on)
			Expect(samples).To(Equal([]int64{5}))
			Expect(clocks).To(Equal([]uint32{uint32(idx)}))
			aSamples, _ := read(ctx, a)
			Expect(aSamples).To(Equal([]int64{6}))
		})

	DescribeTable(
		"Should store the one time of a group under the index of one channel "+
			"and the picked clock of another",
		func(ctx SpecContext, indexFirst bool) {
			idx := channel.Key(GenerateChannelKey())
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      uint32(idx),
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			on := channel.Key(GenerateChannelKey())
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      uint32(on),
				Index:    uint32(idx),
				DataType: telem.Int64T,
			})).To(Succeed())
			k := data(ctx)
			group := channel.Keys{k, on}
			if indexFirst {
				group = channel.Keys{on, k}
			}
			w := mustOpen(ctx, writer.Config{
				Keys:       channel.Keys{k, on},
				Start:      telem.SecondTS,
				TimeGroups: []channel.Keys{group},
			})
			Expect(w.Clocks).To(HaveLen(1))
			picked := w.Clocks[k]
			Expect(picked).ToNot(BeElementOf(channel.Key(0), idx))
			// The time of a group goes under the clock of its first channel.
			clock := picked
			if indexFirst {
				clock = idx
			}
			Expect(w.Write(
				timed(clock, on, seconds(2, 3, 7), 5, 6, 7).
					Append(k, telem.NewSeriesV[int64](50, 60, 70)),
			)).To(BeTrue())
			commit(w)
			samples, clocks := read(ctx, on)
			Expect(samples).To(Equal([]int64{5, 6, 7}))
			Expect(clocks).To(Equal([]uint32{uint32(idx)}))
			samples, clocks = read(ctx, k)
			Expect(samples).To(Equal([]int64{50, 60, 70}))
			Expect(clocks).To(Equal([]uint32{uint32(picked)}))
			// A read of one stamp gives the sample of both channels at it.
			for i, at := range []telem.TimeStamp{2, 3, 7} {
				fr := MustSucceed(db.Read(
					ctx,
					(at * telem.SecondTS).SpanRange(1),
					uint32(on),
					uint32(k),
				))
				Expect(DataOf(fr.Get(uint32(on)))).
					To(Equal(telem.NewSeriesV([]int64{5, 6, 7}[i]).Data))
				Expect(DataOf(fr.Get(uint32(k)))).
					To(Equal(telem.NewSeriesV([]int64{50, 60, 70}[i]).Data))
			}
		},
		Entry("with the time under the index", true),
		Entry("with the time under the picked clock", false),
	)

	Describe("time_of", func() {
		// indexed creates an index and a data channel on it.
		indexed := func(ctx SpecContext) (index, key channel.Key) {
			GinkgoHelper()
			index = channel.Key(GenerateChannelKey())
			key = channel.Key(GenerateChannelKey())
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      uint32(index),
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      uint32(key),
				Index:    uint32(index),
				DataType: telem.Int64T,
			})).To(Succeed())
			return index, key
		}

		It("Should refuse a write that holds the time of the clock of its source", func(
			ctx SpecContext,
		) {
			src, k := data(ctx), data(ctx)
			s := MustSucceed(open(ctx, writer.Config{
				Keys:  channel.Keys{src},
				Start: telem.SecondTS,
			}))
			clock := s.Clocks[src]
			Expect(s.Write(timed(clock, src, seconds(1, 2), 10, 20))).To(BeTrue())
			commit(s)
			Expect(s.Close()).To(Succeed())
			w := MustSucceed(open(ctx, writer.Config{
				Keys:   channel.Keys{k},
				TimeOf: src,
				Start:  telem.SecondTS,
			}))
			Expect(w.Clocks).To(Equal(writer.PickedClocks{k: clock}))
			holdsTime := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("takes its time from its time_of channel")),
			)
			Expect(w.Write(timed(clock, k, seconds(1), 5))).Error().To(holdsTime)
			Expect(w.Close()).To(holdsTime)
			samples, _ := read(ctx, k)
			Expect(samples).To(BeEmpty())
		})

		DescribeTable(
			"Should refuse a writer with time_of that mixes channels with and without "+
				"an index channel",
			func(ctx SpecContext, mode writer.Mode, unindexedFirst bool) {
				idx, src := indexed(ctx)
				a, u := channel.Key(GenerateChannelKey()), data(ctx)
				Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
					Key:      uint32(a),
					Index:    uint32(idx),
					DataType: telem.Int64T,
				})).To(Succeed())
				s := MustSucceed(open(ctx, writer.Config{
					Keys:  channel.Keys{idx, src},
					Start: telem.SecondTS,
				}))
				Expect(s.Write(timed(idx, src, seconds(1, 2), 10, 20))).To(BeTrue())
				commit(s)
				Expect(s.Close()).To(Succeed())
				keys := channel.Keys{a, u}
				if unindexedFirst {
					keys = channel.Keys{u, a}
				}
				cfg := writer.Config{
					Keys:   keys,
					TimeOf: src,
					Start:  telem.SecondTS,
					Mode:   mode,
				}
				Expect(open(ctx, cfg)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("time_of")),
					MatchError(ContainSubstring(
						"channel <%d>: has an index channel: channel <%d>: has none",
						a,
						u,
					)),
				))
				for _, key := range keys {
					cfg.Keys = channel.Keys{key}
					w := MustSucceed(open(ctx, cfg))
					Expect(w.Close()).To(Succeed())
				}
			},
			Entry("that stores and streams", writer.ModePersistStream, false),
			Entry("that only stores", writer.ModePersistOnly, false),
			Entry("with the channel without an index first",
				writer.ModePersistStream, true),
		)

		DescribeTable(
			"Should keep the committed samples of a writer that closes before "+
				"its live source syncs",
			func(ctx SpecContext, withIndex bool) {
				var idx, src, k channel.Key
				if withIndex {
					idx, src = indexed(ctx)
					k = channel.Key(GenerateChannelKey())
					Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
						Key:      uint32(k),
						Index:    uint32(idx),
						DataType: telem.Int64T,
					})).To(Succeed())
				} else {
					src, k = data(ctx), data(ctx)
				}
				// Neither session syncs on its own in the spec.
				openAuto := func(cfg writer.Config) *writer.Writer {
					GinkgoHelper()
					cfg.Start = telem.SecondTS
					cfg.EnableAutoCommit = new(true)
					cfg.AutoIndexPersistInterval = telem.Hour
					cfg.Sync = new(true)
					return MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
				}
				source := writer.Config{
					ControlSubject: control.Subject{Key: "source", Name: "source"},
					Keys:           channel.Keys{src},
				}
				if withIndex {
					source.Keys = channel.Keys{idx, src}
				}
				s := openAuto(source)
				clock := idx
				if !withIndex {
					clock = s.Clocks[src]
				}
				Expect(
					s.Write(timed(clock, src, seconds(1, 2, 3), 10, 20, 30)),
				).To(BeTrue())
				w := openAuto(writer.Config{
					ControlSubject: testSubject,
					Keys:           channel.Keys{k},
					TimeOf:         src,
				})
				Expect(
					w.Write(frame.NewUnary(k, telem.NewSeriesV[int64](5, 6))),
				).To(BeTrue())
				samples, _ := read(ctx, k)
				Expect(samples).To(Equal([]int64{5, 6}))
				Expect(w.Close()).To(Succeed())
				samples, _ = read(ctx, k)
				Expect(samples).To(Equal([]int64{5, 6}))
				Expect(s.Close()).To(Succeed())
				series := restarted(ctx, k)
				Expect(series).To(HaveLen(1))
				Expect(series[0]).To(MatchSeriesDataV[int64](5, 6))
				Expect(
					series[0].TimeRange,
				).To(Equal(telem.SecondTS.Range(2*telem.SecondTS + 1)))
			},
			Entry("with an index", true),
			Entry("with no index", false),
		)

		Describe("a live source that no timer syncs", func() {
			// auto opens a session that commits each write and does not sync on its
			// own.
			auto := func(
				ctx SpecContext,
				name string,
				auth control.Authority,
				cfg writer.Config,
			) *writer.Writer {
				GinkgoHelper()
				cfg.ControlSubject = control.Subject{Key: name, Name: name}
				cfg.Authorities = []control.Authority{auth}
				cfg.Start = cmp.Or(cfg.Start, telem.SecondTS)
				cfg.EnableAutoCommit = new(true)
				cfg.AutoIndexPersistInterval = telem.Hour
				cfg.Sync = new(true)
				w := MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
				DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
				return w
			}
			timesOf := func(
				ctx SpecContext,
				name string,
				source, key channel.Key,
			) *writer.Writer {
				GinkgoHelper()
				return auto(ctx, name, 100, writer.Config{
					Keys:   channel.Keys{key},
					TimeOf: source,
				})
			}
			// stored returns the samples of key that the open DB holds, and those that
			// a DB opened after a crash of this one holds.
			stored := func(ctx SpecContext, key channel.Key) (live, crashed []int64) {
				GinkgoHelper()
				live, _ = read(ctx, key)
				for _, s := range restarted(ctx, key) {
					crashed = append(crashed, s.Unmarshal[int64]()...)
				}
				return live, crashed
			}

			It("Should make a commit durable while the source stays open", func(
				ctx SpecContext,
			) {
				src, k := data(ctx), data(ctx)
				s := auto(ctx, "source", 100, writer.Config{Keys: channel.Keys{src}})
				Expect(s.Write(timed(
					s.Clocks[src],
					src,
					seconds(1, 2, 3),
					10,
					20,
					30,
				))).To(BeTrue())
				// A writer that does not auto commit syncs each commit.
				w := mustOpen(ctx, writer.Config{
					Keys:   channel.Keys{k},
					TimeOf: src,
					Start:  telem.SecondTS,
				})
				Expect(
					w.Write(frame.NewUnary(k, telem.NewSeriesV[int64](5, 6))),
				).To(BeTrue())
				commit(w)
				live, crashed := stored(ctx, k)
				Expect(live).To(Equal([]int64{5, 6}))
				Expect(crashed).To(Equal([]int64{5, 6}))
			})

			It("Should store a channel with no index on the index of its source", func(
				ctx SpecContext,
			) {
				idx, src := indexed(ctx)
				k, next := data(ctx), data(ctx)
				s := auto(ctx, "source", 100, writer.Config{
					Keys: channel.Keys{idx, src},
				})
				Expect(s.Write(timed(idx, src, seconds(1, 2), 10, 20))).To(BeTrue())
				w := timesOf(ctx, "writer", src, k)
				Expect(w.Clocks).To(Equal(writer.PickedClocks{k: idx}))
				Expect(
					w.Write(frame.NewUnary(k, telem.NewSeriesV[int64](5, 6))),
				).To(BeTrue())
				// A second writer takes the time of k, which the writer of idx stamps.
				after := timesOf(ctx, "after", k, next)
				Expect(
					after.Write(frame.NewUnary(next, telem.NewSeriesV[int64](7, 8))),
				).To(BeTrue())
				Expect(after.Close()).To(Succeed())
				Expect(w.Close()).To(Succeed())
				for key, want := range map[channel.Key][]int64{k: {5, 6}, next: {7, 8}} {
					live, crashed := stored(ctx, key)
					Expect(live).To(Equal(want))
					Expect(crashed).To(Equal(want))
					_, clocks := read(ctx, key)
					Expect(clocks).To(Equal([]uint32{uint32(idx)}))
				}
				Expect(MustSucceed(db.Read(
					ctx,
					telem.TimeRangeMax,
					uint32(k),
				)).Get(uint32(k)).Series[0].TimeRange).
					To(Equal(telem.SecondTS.Range(2*telem.SecondTS + 1)))
				// A later writer of k gives its own time, on a clock that is no index.
				own := auto(ctx, "own", 100, writer.Config{
					Keys:  channel.Keys{k},
					Start: 5 * telem.SecondTS,
				})
				Expect(own.Clocks[k]).ToNot(Equal(idx))
				Expect(own.Write(timed(own.Clocks[k], k, seconds(5), 9))).To(BeTrue())
				samples, clocks := read(ctx, k)
				Expect(samples).To(Equal([]int64{5, 6, 9}))
				Expect(clocks).
					To(Equal([]uint32{uint32(idx), uint32(own.Clocks[k])}))
			})

			It("Should keep the samples of a writer whose source takes its time from "+
				"another live channel", func(ctx SpecContext) {
				root, src, k := data(ctx), data(ctx), data(ctx)
				r := auto(ctx, "root", 100, writer.Config{Keys: channel.Keys{root}})
				Expect(r.Write(
					timed(r.Clocks[root], root, seconds(1, 2), 1, 2),
				)).To(BeTrue())
				s := timesOf(ctx, "source", root, src)
				Expect(
					s.Write(frame.NewUnary(src, telem.NewSeriesV[int64](10, 20))),
				).To(BeTrue())
				w := timesOf(ctx, "writer", src, k)
				Expect(
					w.Write(frame.NewUnary(k, telem.NewSeriesV[int64](5, 6))),
				).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				live, crashed := stored(ctx, k)
				Expect(live).To(Equal([]int64{5, 6}))
				Expect(crashed).To(Equal([]int64{5, 6}))
			})

			DescribeTable(
				"Should keep the samples of a writer whose source a takeover moved",
				func(ctx SpecContext, back bool) {
					src, k := data(ctx), data(ctx)
					first := auto(ctx, "first", 10, writer.Config{
						Keys: channel.Keys{src},
					})
					second := auto(ctx, "second", 5, writer.Config{
						Keys:  channel.Keys{src},
						Start: 5 * telem.SecondTS,
					})
					write := func(w *writer.Writer, s ...telem.TimeStamp) {
						GinkgoHelper()
						samples := make([]int64, len(s))
						Expect(w.Write(timed(w.Clocks[src], src, s, samples...))).
							To(BeTrue())
					}
					var (
						one  = uint32(first.Clocks[src])
						two  = uint32(second.Clocks[src])
						on   = []uint32{one, two}
						want = []int64{1, 2, 5, 6}
					)
					write(first, 1, 2)
					setAuthority(second, 200)
					write(second, 5, 6)
					if back {
						setAuthority(second, 5)
						write(first, 8, 9)
						on, want = append(on, one), append(want, 8, 9)
					}
					w := timesOf(ctx, "writer", src, k)
					Expect(
						w.Write(frame.NewUnary(k, telem.NewSeries(want))),
					).To(BeTrue())
					Expect(w.Close()).To(Succeed())
					live, crashed := stored(ctx, k)
					Expect(live).To(Equal(want))
					Expect(crashed).To(Equal(want))
					_, clocks := read(ctx, k)
					Expect(clocks).To(Equal(on))
				},
				Entry("to another session", false),
				Entry("to another session and back", true),
			)

			It("Should keep the samples of a writer whose source a pause moved", func(
				ctx SpecContext,
			) {
				src, other, k := data(ctx), data(ctx), data(ctx)
				s := auto(ctx, "source", 100, writer.Config{
					Keys: channel.Keys{src, other},
				})
				clock, at := s.Clocks[src], telem.SecondTS
				var want []int64
				write := func(withSource bool) {
					GinkgoHelper()
					fr := frame.NewMulti(
						channel.Keys{clock, other},
						[]telem.Series{
							telem.NewSeriesV(at),
							telem.NewSeriesV(int64(at)),
						},
					)
					if withSource {
						fr = fr.Append(src, telem.NewSeriesV(int64(at)))
						want = append(want, int64(at))
					}
					Expect(s.Write(fr)).To(BeTrue())
					at += telem.MillisecondTS
				}
				write(true)
				for range 70 {
					write(false)
					write(true)
				}
				_, moved := read(ctx, src)
				Expect(moved[len(moved)-1]).ToNot(Equal(uint32(clock)))
				w := timesOf(ctx, "writer", src, k)
				Expect(w.Write(frame.NewUnary(k, telem.NewSeries(want)))).To(BeTrue())
				Expect(w.Close()).To(Succeed())
				live, crashed := stored(ctx, k)
				Expect(live).To(Equal(want))
				Expect(crashed).To(Equal(want))
				_, clocks := read(ctx, k)
				Expect(slices.Compact(clocks)).To(Equal(slices.Compact(moved)))
			})
		})

		It("Should refuse a channel with an index whose source has none", func(
			ctx SpecContext,
		) {
			_, k := indexed(ctx)
			Expect(open(ctx, writer.Config{
				Keys:   channel.Keys{k},
				TimeOf: data(ctx),
				Start:  telem.SecondTS,
			})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"has an index channel, and the time_of source has none",
				)),
			))
		})
	})

	It("Should refuse a writer of lower authority on a channel with no index", func(
		ctx SpecContext,
	) {
		k := data(ctx)
		high := mustOpen(ctx, writer.Config{
			Keys:           channel.Keys{k},
			Start:          telem.SecondTS,
			Authorities:    []control.Authority{control.AuthorityAbsolute},
			ControlSubject: control.Subject{Name: "high", Key: "high"},
		})
		low := mustOpen(ctx, writer.Config{
			Keys:           channel.Keys{k},
			Start:          telem.SecondTS,
			Authorities:    []control.Authority{10},
			ControlSubject: control.Subject{Name: "low", Key: "low"},
		})
		Expect(low.Write(timed(low.Clocks[k], k, seconds(5), 50))).To(BeFalse())
		Expect(high.Write(timed(high.Clocks[k], k, seconds(1), 10))).To(BeTrue())
		commit(high)
		samples, _ := read(ctx, k)
		Expect(samples).To(Equal([]int64{10}))
	})

	Describe("The takeover of a channel by a session on another clock", func() {
		// session opens the session name on keys, one group, from start.
		session := func(
			ctx SpecContext,
			name string,
			auth control.Authority,
			start telem.TimeStamp,
			keys ...channel.Key,
		) *writer.Writer {
			GinkgoHelper()
			return mustOpen(ctx, writer.Config{
				Keys:           keys,
				Start:          start,
				Authorities:    []control.Authority{auth},
				ControlSubject: control.Subject{Name: name, Key: name},
			})
		}
		// write writes one sample of key with w at the second at, and commits it.
		write := func(
			w *writer.Writer,
			key channel.Key,
			at telem.TimeStamp,
			sample int64,
		) {
			GinkgoHelper()
			Expect(w.Write(timed(w.Clocks[key], key, seconds(at), sample))).
				To(BeTrue())
			commit(w)
		}
		// reopened returns the series of key in a DB on a copy of the files.
		reopened := func(ctx SpecContext, key channel.Key) []telem.Series {
			GinkgoHelper()
			image := fs.NewMem()
			Expect(fs.CopyDir(fsys, image, "")).To(Succeed())
			probe := MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(image),
				cesium.WithIdentity(db.Identity().DB),
				cesium.WithLogFileSize(logFileSize),
			))
			stop := StartRun(probe.Run)
			series := MustSucceed(probe.Read(ctx, telem.TimeRangeMax, uint32(key))).
				Get(uint32(key)).Series
			stop()
			Expect(probe.Close(ctx)).To(Succeed())
			return series
		}

		It("Should store the samples of each session on its own clock", func(
			ctx SpecContext,
		) {
			k := data(ctx)
			first := session(ctx, "first", 10, telem.SecondTS, k)
			write(first, k, 1, 10)
			second := session(ctx, "second", 200, 5*telem.SecondTS, k)
			Expect(second.Clocks[k]).ToNot(Equal(first.Clocks[k]))
			write(second, k, 5, 50)
			Expect(first.Write(timed(first.Clocks[k], k, seconds(6), 60))).
				To(BeFalse())
			samples, clocks := read(ctx, k)
			Expect(samples).To(Equal([]int64{10, 50}))
			Expect(clocks).To(Equal([]uint32{
				uint32(first.Clocks[k]),
				uint32(second.Clocks[k]),
			}))
		})

		It("Should keep every sample in time order when control moves back and forth",
			func(ctx SpecContext) {
				k := data(ctx)
				first := session(ctx, "first", 100, telem.SecondTS, k)
				second := session(ctx, "second", 10, telem.SecondTS, k)
				write(first, k, 1, 10)
				var want []int64
				for i := range telem.TimeStamp(4) {
					setAuthority(second, 200)
					write(second, k, 2+2*i, int64(20+20*i))
					setAuthority(second, 10)
					write(first, k, 3+2*i, int64(30+20*i))
					want = append(want, int64(20+20*i), int64(30+20*i))
				}
				want = append([]int64{10}, want...)
				samples, _ := read(ctx, k)
				Expect(samples).To(Equal(want))
				Expect(second.Close()).To(Succeed())
				Expect(first.Close()).To(Succeed())
				samples = samples[:0]
				for _, s := range reopened(ctx, k) {
					samples = append(samples, s.Unmarshal[int64]()...)
				}
				Expect(samples).To(Equal(want))
			})

		DescribeTable(
			"Should keep every sample of a session that wrote nothing while other "+
				"sessions wrote to its channel and closed",
			func(ctx SpecContext, others, grouped int) {
				keys := make([]channel.Key, grouped)
				for i := range keys {
					keys[i] = data(ctx)
				}
				k := keys[0]
				first := session(ctx, "first", 100, telem.SecondTS, keys...)
				writeFirst := func(at telem.TimeStamp) {
					GinkgoHelper()
					fr := frame.NewMulti(
						channel.Keys{first.Clocks[k]},
						[]telem.Series{telem.NewSeriesSecondsTSV(at)},
					)
					for _, key := range keys {
						fr = fr.Append(key, telem.NewSeriesV(int64(at)))
					}
					Expect(first.Write(fr)).To(BeTrue())
					commit(first)
				}
				writeFirst(1)
				at := telem.TimeStamp(2)
				want := append(make([]int64, 0, 3+3*others), 1)
				for range others {
					other := MustSucceed(open(ctx, writer.Config{
						Keys:           channel.Keys{k},
						Start:          at * telem.SecondTS,
						Authorities:    []control.Authority{200},
						ControlSubject: control.Subject{Name: "other", Key: "other"},
					}))
					for range 3 {
						write(other, k, at, int64(at))
						want = append(want, int64(at))
						at++
					}
					Expect(other.Close()).To(Succeed())
				}
				writeFirst(at)
				writeFirst(at + 1)
				want = append(want, int64(at), int64(at+1))
				samples, _ := read(ctx, k)
				Expect(samples).To(Equal(want))
				for _, key := range keys[1:] {
					samples, _ = read(ctx, key)
					Expect(samples).To(Equal([]int64{1, int64(at), int64(at + 1)}))
				}
				Expect(first.Close()).To(Succeed())
				samples = samples[:0]
				for _, s := range reopened(ctx, k) {
					samples = append(samples, s.Unmarshal[int64]()...)
				}
				Expect(samples).To(Equal(want))
			},
			Entry("with one other session", 1, 1),
			Entry("with two other sessions, one after the other", 2, 1),
			Entry("with a session that takes one of three channels", 1, 3),
		)

		DescribeTable("Should take one channel from a group, and leave the others",
			func(ctx SpecContext, swap bool) {
				// The entries of the two groups are locked in the order of their first
				// channels, so each session is the first of them once.
				a, b := data(ctx), data(ctx)
				if (a > b) != swap {
					a, b = b, a
				}
				both := session(ctx, "both", 100, telem.SecondTS, a, b)
				clock := both.Clocks[a]
				frameAt := func(at telem.TimeStamp, sample int64) frame.Frame {
					return frame.NewMulti(channel.Keys{clock, a, b}, []telem.Series{
						telem.NewSeriesSecondsTSV(at),
						telem.NewSeriesV(sample),
						telem.NewSeriesV(sample + 1),
					})
				}
				Expect(both.Write(frameAt(1, 10))).To(BeTrue())
				commit(both)
				one := session(ctx, "one", 200, 2*telem.SecondTS, b)
				write(one, b, 2, 21)
				Expect(both.Write(frameAt(3, 30))).To(BeFalse())
				_, _ = MustSucceed2(both.Commit())
				setAuthority(one, 10)
				Expect(both.Write(frameAt(4, 40))).To(BeTrue())
				commit(both)
				samples, _ := read(ctx, a)
				Expect(samples).To(Equal([]int64{10, 30, 40}))
				samples, _ = read(ctx, b)
				Expect(samples).To(Equal([]int64{11, 21, 41}))
			},
			Entry("when the channel comes after the other one", false),
			Entry("when the channel comes before the other one", true),
		)

		It("Should give the channel to a session with no start at its first write",
			func(ctx SpecContext) {
				k := data(ctx)
				first := session(ctx, "first", 10, telem.SecondTS, k)
				write(first, k, 1, 10)
				idle := session(ctx, "idle", 200, 0, k)
				write(idle, k, 5, 50)
				write(idle, k, 6, 60)
				samples, _ := read(ctx, k)
				Expect(samples).To(Equal([]int64{10, 50, 60}))
			})

		It(
			"Should give the channel to a session after one that never wrote releases it",
			func(ctx SpecContext) {
				k := data(ctx)
				first := session(
					ctx,
					"first",
					control.AuthorityAbsolute,
					telem.SecondTS,
					k,
				)
				setAuthority(first, 0)
				second := MustSucceed(open(ctx, writer.Config{
					Keys:              channel.Keys{k},
					Start:             2 * telem.SecondTS,
					Authorities:       []control.Authority{control.AuthorityAbsolute},
					ControlSubject:    control.Subject{Name: "second", Key: "second"},
					ErrOnUnauthorized: new(true),
				}))
				write(second, k, 2, 20)
				Expect(second.Close()).To(Succeed())
				write(first, k, 9, 90)
				samples, _ := read(ctx, k)
				Expect(samples).To(Equal([]int64{20, 90}))
			},
		)

		It("Should fail a first write of a session with no start that overlaps the "+
			"samples of the other session", func(ctx SpecContext) {
			k := data(ctx)
			first := session(ctx, "first", 10, telem.SecondTS, k)
			Expect(first.Write(timed(
				first.Clocks[k],
				k,
				seconds(1, 5),
				10,
				50,
			))).To(BeTrue())
			commit(first)
			idle := MustSucceed(open(ctx, writer.Config{
				Keys:           channel.Keys{k},
				Authorities:    []control.Authority{200},
				ControlSubject: control.Subject{Name: "idle", Key: "idle"},
			}))
			overlap := MatchError(validate.ErrValidation)
			Expect(idle.Write(timed(idle.Clocks[k], k, seconds(3), 30))).To(BeTrue())
			Expect(idle.Commit()).Error().To(overlap)
			Expect(idle.Close()).To(overlap)
			samples, _ := read(ctx, k)
			Expect(samples).To(Equal([]int64{10, 50}))
		})

		It("Should store a first write of a session with no start in a gap between "+
			"the samples of the other session", func(ctx SpecContext) {
			k := data(ctx)
			// Each session starts a segment, and a gap inside of one takes no write.
			before := session(ctx, "before", 10, telem.SecondTS, k)
			write(before, k, 1, 10)
			Expect(before.Close()).To(Succeed())
			first := session(ctx, "first", 10, 9*telem.SecondTS, k)
			write(first, k, 9, 90)
			idle := session(ctx, "idle", 200, 0, k)
			write(idle, k, 5, 50)
			samples, _ := read(ctx, k)
			Expect(samples).To(Equal([]int64{10, 50, 90}))
			samples = samples[:0]
			for _, s := range reopened(ctx, k) {
				samples = append(samples, s.Unmarshal[int64]()...)
			}
			Expect(samples).To(Equal([]int64{10, 50, 90}))
		})

		DescribeTable("Should store the samples of each session in its own data type",
			func(ctx SpecContext, after telem.Series) {
				k := data(ctx)
				first := session(ctx, "first", 10, telem.SecondTS, k)
				write(first, k, 1, 10)
				second := mustOpen(ctx, writer.Config{
					Keys:           channel.Keys{k},
					Start:          5 * telem.SecondTS,
					Authorities:    []control.Authority{200},
					ControlSubject: control.Subject{Name: "second", Key: "second"},
					DataTypes: map[channel.Key]telem.DataType{
						k: after.DataType,
					},
				})
				Expect(second.Write(frame.NewMulti(
					channel.Keys{second.Clocks[k], k},
					[]telem.Series{telem.NewSeriesSecondsTSV(5), after},
				))).To(BeTrue())
				commit(second)
				check := func(series []telem.Series) {
					GinkgoHelper()
					Expect(series).To(HaveLen(2))
					Expect(series[0].Unmarshal[int64]()).To(Equal([]int64{10}))
					Expect(series[1].DataType).To(Equal(after.DataType))
					Expect(series[1].Data).To(Equal(after.Data))
					Expect(series[1].Clock).To(Equal(uint32(second.Clocks[k])))
				}
				check(MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(k))).
					Get(uint32(k)).Series)
				check(reopened(ctx, k))
			},
			Entry("of the same density", telem.NewSeriesV(4.25)),
			Entry("of another density", telem.NewSeriesV[float32](4.25)),
			Entry("of a variable density", telem.NewSeriesV("ccc")),
		)

		// The frames leave a out until storage moves it to a clock of its own. The
		// second session then takes it, with one commit of the first in flight or not.
		DescribeTable("Should take a channel that a pause moved, and give it back",
			func(ctx SpecContext, committed bool) {
				a, b := data(ctx), data(ctx)
				first := session(ctx, "first", 100, telem.SecondTS, a, b)
				declared := first.Clocks[a]
				at := telem.SecondTS
				var wantA, wantB []int64
				frameOf := func(keys ...channel.Key) frame.Frame {
					series := make([]telem.Series, 0, len(keys)+1)
					series = append(series, telem.NewSeriesV(at))
					for _, key := range keys {
						series = append(series, telem.NewSeriesV(int64(at)))
						if key == a {
							wantA = append(wantA, int64(at))
						} else {
							wantB = append(wantB, int64(at))
						}
					}
					at += telem.MillisecondTS
					return frame.NewMulti(
						append(channel.Keys{declared}, keys...),
						series,
					)
				}
				Expect(first.Write(frameOf(a, b))).To(BeTrue())
				commit(first)
				for range 70 {
					Expect(first.Write(frameOf(b))).To(BeTrue())
					commit(first)
					Expect(first.Write(frameOf(a, b))).To(BeTrue())
					commit(first)
				}
				_, clocks := read(ctx, a)
				Expect(clocks[0]).To(Equal(uint32(declared)))
				Expect(clocks[len(clocks)-1]).ToNot(Equal(uint32(declared)))
				Expect(first.Clocks[a]).To(Equal(declared))
				Expect(first.Write(frameOf(a, b))).To(BeTrue())
				if committed {
					commit(first)
				}
				second := session(ctx, "second", 200, at, a)
				at += telem.MillisecondTS
				Expect(second.Write(frame.NewMulti(
					channel.Keys{second.Clocks[a], a},
					[]telem.Series{telem.NewSeriesV(at), telem.NewSeriesV(int64(at))},
				))).To(BeTrue())
				commit(second)
				wantA = append(wantA, int64(at))
				at += telem.MillisecondTS
				Expect(first.Write(frameOf(b))).To(BeTrue())
				commit(first)
				setAuthority(second, 10)
				Expect(first.Write(frameOf(a, b))).To(BeTrue())
				commit(first)
				samples, _ := read(ctx, a)
				Expect(samples).To(Equal(wantA))
				samples, _ = read(ctx, b)
				Expect(samples).To(Equal(wantB))
				Expect(second.Close()).To(Succeed())
				Expect(first.Close()).To(Succeed())
				for key, want := range map[channel.Key][]int64{a: wantA, b: wantB} {
					samples = samples[:0]
					for _, s := range reopened(ctx, key) {
						samples = append(samples, s.Unmarshal[int64]()...)
					}
					Expect(samples).To(Equal(want))
				}
			},
			Entry("with its samples committed", true),
			Entry("with samples that no commit stored yet", false),
		)

		It("Should relay the samples of each session on its clock, in order", func(
			ctx SpecContext,
		) {
			k := data(ctx)
			first := session(ctx, "first", 10, telem.SecondTS, k)
			write(first, k, 1, 10)
			second := session(ctx, "second", 200, 5*telem.SecondTS, k)
			write(second, k, 5, 50)
			for _, want := range []struct {
				w      *writer.Writer
				sample int64
			}{{first, 10}, {second, 50}} {
				var res relay.Response
				Eventually(ctx, db.writes.Outlet()).Should(Receive(&res))
				series := res.Frame.Get(k).Series
				Expect(series).To(ConsistOf(
					MatchSeriesData(telem.NewSeriesV(want.sample)),
				))
				Expect(series[0].Clock).To(Equal(uint32(want.w.Clocks[k])))
			}
		})
	})
})
