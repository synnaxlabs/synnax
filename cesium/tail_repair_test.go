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
	"cmp"
	"context"
	"os"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Repair of damaged segment tails", func() {
	var stop func()
	BeforeEach(func() {
		DeferCleanup(func() { stop = nil })
	})
	var (
		fs              *xfs.MemFS
		db              *cesium.DB
		idx, data, text cesium.ChannelKey
	)
	BeforeEach(func() {
		DeferCleanup(func() { fs, db = nil, nil })
	})
	BeforeEach(func(ctx SpecContext) {
		fs = xfs.NewMem()
		db = DeferCloseContext(openDBOnFS(ctx, fs, cesium.WithPointerLog()))
		stop = StartRun(db.Run)
		idx, data, text = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		createWithIndex(ctx, db, idx, data, telem.Int64T)
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: text, Index: idx, DataType: telem.StringT,
		})).To(Succeed())
	})
	stamp := func(i int) telem.TimeStamp {
		return telem.SecondTS + telem.TimeStamp(i)*telem.MillisecondTS
	}
	open := func(ctx context.Context, first int, keys ...cesium.ChannelKey) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: append([]cesium.ChannelKey{idx}, keys...),
			Clock:    idx,
			Start:    stamp(first),
		}))
	}
	session := func(ctx context.Context, first, n int, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		w := open(ctx, first, keys...)
		stamps, values := make([]telem.TimeStamp, n), make([]int64, n)
		for i := range n {
			stamps[i], values[i] = stamp(first+i), int64(first+i)
		}
		series := []telem.Series{telem.NewSeries(stamps)}
		for _, k := range keys {
			if k == text {
				strs := make([]string, n)
				for i := range strs {
					strs[i] = strings.Repeat("x", 8000)
				}
				series = append(series, telem.NewSeriesV(strs...))
			} else {
				series = append(series, telem.NewSeries(values))
			}
		}
		MustSucceed2(
			w.Write(
				ctx,
				telem.MultiFrame(append([]cesium.ChannelKey{idx}, keys...), series),
				nil,
			),
		)
		MustSucceed2(w.Commit(ctx, nil))
		Expect(w.Sync(ctx)).To(Succeed())
		Expect(w.Close(ctx)).To(Succeed())
	}
	image := func(src xfs.FS) *xfs.MemFS {
		GinkgoHelper()
		cp := xfs.NewMem()
		Expect(xfs.CopyDir(src, cp, "")).To(Succeed())
		return cp
	}
	file := func(src xfs.FS, key cesium.ChannelKey) xfs.File {
		GinkgoHelper()
		dir := MustSucceed(src.Sub(channelKeyToPath(key)))
		var names []string
		for _, info := range MustSucceed(dir.List("")) {
			if strings.HasSuffix(info.Name(), ".seg") {
				names = append(names, info.Name())
			}
		}
		Expect(names).To(HaveLen(1))
		return MustSucceed(dir.Open(names[0], os.O_RDWR))
	}
	tear := func(src xfs.FS, key cesium.ChannelKey, end int64, short bool) {
		GinkgoHelper()
		f := file(src, key)
		Expect(MustSucceed(f.Stat()).Size()).To(Equal(end))
		start := end &^ 4095
		if short {
			Expect(f.Truncate(start)).To(Succeed())
		} else {
			MustSucceed(f.WriteAt(make([]byte, end-start), start))
		}
		Expect(f.Close()).To(Succeed())
	}
	expectSamples := func(ctx context.Context, d *cesium.DB, key cesium.ChannelKey, from, to int) {
		GinkgoHelper()
		fr := MustSucceed(d.Read(ctx, telem.TimeRangeMax, key))
		Expect(fr.Get(key).Len()).To(Equal(int64(to - from)))
		if key == data {
			want := make([]int64, to-from)
			for i := range want {
				want[i] = int64(from + i)
			}
			got := make([]int64, 0, to-from)
			for _, s := range fr.Get(key).Series {
				got = append(got, s.Unmarshal[int64]()...)
			}
			Expect(got).To(Equal(want))
		}
	}
	It(
		"Should keep only the checked block on two opens of a short file",
		func(ctx SpecContext) {
			const n = 12000
			session(ctx, 0, n, data)
			cp := image(fs)
			tear(cp, data, 96004, true)
			var reported []error
			re := openDBOnFS(
				ctx,
				cp,
				cesium.WithPointerLog(),
				cesium.WithErrorHandler(func(err error) {
					reported = append(reported, err)
				}),
			)
			Expect(reported).To(ConsistOf(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring("dropped the samples of key %d", data)),
				MatchError(ContainSubstring("dropped the samples of key %d", idx)),
			)))
			expectSamples(ctx, re, data, 0, 8192)
			expectSamples(ctx, re, idx, 0, 8192)
			again := mustOpenDBOnFS(ctx, image(cp), cesium.WithPointerLog())
			Expect(re.Close(ctx)).To(Succeed())
			expectSamples(ctx, again, data, 0, 8192)
			expectSamples(ctx, again, idx, 0, 8192)
		},
	)
	DescribeTable(
		"Should keep all data without a valid trailer",
		func(ctx SpecContext, missing bool) {
			session(ctx, 0, 8192, data)
			cp := image(fs)
			tear(cp, data, 65540, missing)
			var reported []error
			re := openDBOnFS(
				ctx,
				cp,
				cesium.WithPointerLog(),
				cesium.WithErrorHandler(
					func(err error) { reported = append(reported, err) },
				),
			)
			msg := "block or trailer"
			if missing {
				msg = "lost trailer"
			}
			Expect(reported).To(ConsistOf(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring(msg)),
				Not(MatchError(ContainSubstring("dropped"))),
			)))
			expectSamples(ctx, re, idx, 0, 8192)
			expectSamples(ctx, re, data, 0, 8192)
			checked := mustOpenDBOnFS(
				ctx,
				image(cp),
				cesium.WithPointerLog(),
				cesium.WithReadsChecked(),
			)
			Expect(re.Close(ctx)).To(Succeed())
			Expect(
				checked.Read(ctx, telem.TimeRangeMax, data),
			).Error().
				To(MatchError(place.ErrCorrupt))
			expectSamples(ctx, checked, idx, 0, 8192)
		},
		Entry("when only its bytes are absent", true),
		Entry("when its checksum fails", false),
	)
	DescribeTable("Should cut only the absent sample after a full block",
		func(ctx SpecContext, size int64) {
			peer := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key: peer, Index: idx, DataType: telem.Int64T,
			})).To(Succeed())
			session(ctx, 0, 8193, data, peer)
			cp := image(fs)
			f := file(cp, data)
			Expect(f.Truncate(size)).To(Succeed())
			before := make([]byte, size)
			MustSucceed(f.ReadAt(before, 0))
			Expect(f.Close()).To(Succeed())
			for _, checked := range []bool{false, true} {
				src := image(cp)
				for pass := range 2 {
					var reports []error
					opts := []cesium.Option{
						cesium.WithPointerLog(),
						cesium.WithErrorHandler(func(err error) {
							reports = append(reports, err)
						}),
					}
					if checked {
						opts = append(opts, cesium.WithReadsChecked())
					}
					re := openDBOnFS(ctx, src, opts...)
					if pass == 0 {
						Expect(reports).To(ConsistOf(MatchError(place.ErrCorrupt)))
						Expect(
							reports[0],
						).To(MatchError(ContainSubstring("short segment")))
						for _, key := range []cesium.ChannelKey{data, peer, idx} {
							Expect(reports[0]).To(MatchError(ContainSubstring(
								"dropped the samples of key %d from %d to %d",
								key, stamp(8191)+1, stamp(8192)+1,
							)))
						}
						Expect(strings.Contains(reports[0].Error(), "lost trailer")).
							To(Equal(size < 65540))
					} else {
						Expect(reports).To(BeEmpty())
					}
					if checked && size < 65540 {
						Expect(re.Read(ctx, telem.TimeRangeMax, data)).Error().
							To(MatchError(place.ErrCorrupt))
					} else {
						expectSamples(ctx, re, data, 0, 8192)
					}
					expectSamples(ctx, re, peer, 0, 8192)
					expectSamples(ctx, re, idx, 0, 8192)
					Expect(re.Close(ctx)).To(Succeed())
					f := file(src, data)
					Expect(MustSucceed(f.Stat()).Size()).To(Equal(size))
					after := make([]byte, size)
					MustSucceed(f.ReadAt(after, 0))
					Expect(f.Close()).To(Succeed())
					Expect(after).To(Equal(before))
				}
			}
		},
		Entry("without a trailer", int64(65536)),
		Entry("with one trailer byte", int64(65537)),
		Entry("with two trailer bytes", int64(65538)),
		Entry("with three trailer bytes", int64(65539)),
		Entry("with an intact trailer", int64(65540)),
	)
	DescribeTable("Should keep the records when the lost trailer prevents a cut",
		func(ctx SpecContext, clock bool) {
			key, n := text, 9
			if clock {
				key, n = idx, 8193
				session(ctx, 0, n, data)
			} else {
				session(ctx, 0, n, data, text)
			}
			cp := image(fs)
			f := file(cp, key)
			Expect(f.Truncate(65536)).To(Succeed())
			Expect(f.Close()).To(Succeed())
			var reports []error
			re := openDBOnFS(
				ctx,
				cp,
				cesium.WithPointerLog(),
				cesium.WithErrorHandler(
					func(err error) { reports = append(reports, err) },
				),
			)
			Expect(reports).To(ConsistOf(SatisfyAll(
				MatchError(ContainSubstring("lost trailer")),
				MatchError(ContainSubstring("short segment")),
				Not(MatchError(ContainSubstring("dropped"))),
			)))
			expectSamples(ctx, re, data, 0, n)
			Expect(re.Close(ctx)).To(Succeed())
			next := mustOpenDBOnFS(
				ctx,
				cp,
				cesium.WithPointerLog(),
				cesium.WithReadsChecked(),
			)
			expectSamples(ctx, next, data, 0, n)
			Expect(
				next.Read(ctx, telem.TimeRangeMax, key),
			).Error().
				To(MatchError(place.ErrCorrupt))
		},
		Entry("of the clock", true),
		Entry("of a block with variable lengths", false),
	)

	DescribeTable(
		"Should keep the absent records after a commit that ends at the lost trailer",
		func(ctx SpecContext, clock bool) {
			key, n := text, 2
			if clock {
				key, n = idx, 8193
				// The gap starts a new pointer at the edge of the block.
				session(ctx, 0, n-1, data)
				session(ctx, n+100, 1, data)
			} else {
				for i, size := range []int{65532, 1} {
					w := open(ctx, i, data, text)
					MustSucceed2(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{idx, data, text},
						[]telem.Series{
							telem.NewSeries([]telem.TimeStamp{stamp(i)}),
							telem.NewSeries([]int64{int64(i)}),
							telem.NewSeriesV(strings.Repeat("x", size)),
						},
					), nil))
					MustSucceed2(w.Commit(ctx, nil))
					Expect(w.Sync(ctx)).To(Succeed())
					Expect(w.Close(ctx)).To(Succeed())
				}
			}
			cp := image(fs)
			f := file(cp, key)
			Expect(f.Truncate(65536)).To(Succeed())
			Expect(f.Close()).To(Succeed())
			var reports []error
			re := openDBOnFS(
				ctx,
				cp,
				cesium.WithPointerLog(),
				cesium.WithErrorHandler(
					func(err error) { reports = append(reports, err) },
				),
			)
			Expect(reports).To(ConsistOf(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring("lost trailer")),
				MatchError(ContainSubstring("short segment")),
				Not(MatchError(ContainSubstring("dropped"))),
			)))
			fr := MustSucceed(re.Read(ctx, telem.TimeRangeMax, data))
			Expect(fr.Get(data).Len()).To(Equal(int64(n)))
			Expect(re.Close(ctx)).To(Succeed())
		},
		Entry("of the clock", true),
		Entry("of a channel with variable lengths", false),
	)

	It(
		"Should cut nothing when the block before the absent sample is damaged",
		func(ctx SpecContext) {
			session(ctx, 0, 8193, data)
			cp := image(fs)
			f := file(cp, data)
			MustSucceed(f.WriteAt([]byte{0xff}, 100))
			Expect(f.Truncate(65540)).To(Succeed())
			Expect(f.Close()).To(Succeed())
			var reports []error
			re := openDBOnFS(
				ctx,
				cp,
				cesium.WithPointerLog(),
				cesium.WithErrorHandler(
					func(err error) { reports = append(reports, err) },
				),
			)
			Expect(reports).To(ConsistOf(SatisfyAll(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring("block or trailer at stream offset 0")),
				Not(MatchError(ContainSubstring("dropped"))),
			)))
			expectSamples(ctx, re, idx, 0, 8193)
			Expect(re.Close(ctx)).To(Succeed())
		},
	)

	It(
		"Should keep a concurrent delete while repairing a takeover",
		func(ctx SpecContext) {
			session(ctx, 0, 12000, data)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			tear(fs, data, 96004, true)
			gate := newReadGateFS(fs)
			re := mustOpenDBOnFS(ctx, gate, cesium.WithPointerLog())
			release := sync.OnceFunc(func() { close(gate.g.release) })
			DeferCleanup(release)
			gate.arm(channelKeyToPath(idx) + "/")
			done := make(chan error, 1)
			go func() {
				w, err := re.OpenWriter(ctx, cesium.WriterConfig{
					Clock:    idx,
					Channels: []cesium.ChannelKey{data},
					Start:    stamp(20000),
				})
				if err == nil {
					err = w.Close(ctx)
				}
				done <- err
			}()
			Eventually(gate.g.entered).Should(BeClosed())
			Expect(re.DeleteTimeRange(ctx, []cesium.ChannelKey{data, idx},
				telem.TimeRange{Start: stamp(0), End: stamp(3)})).To(Succeed())
			release()
			Eventually(done).Should(Receive(Succeed()))
			expectSamples(ctx, re, data, 3, 8192)
			expectSamples(ctx, re, idx, 3, 8192)
		},
	)
	It("Should stop at a whole string in the second session", func(ctx SpecContext) {
		session(ctx, 0, 1, text, data)
		session(ctx, 1, 10, text, data)
		cp := image(fs)
		tear(cp, text, 88044+16, true)
		re := mustOpenDBOnFS(ctx, cp, cesium.WithPointerLog())
		for _, key := range []cesium.ChannelKey{idx, data, text} {
			expectSamples(ctx, re, key, 0, 8)
		}
	})
	It("Should use the first damaged alignment across keys", func(ctx SpecContext) {
		session(ctx, 0, 5000)
		session(ctx, 5000, 9000, data)
		cp := image(fs)
		tear(cp, idx, 112000+4, true)
		tear(cp, data, 72000+4, true)
		re := mustOpenDBOnFS(ctx, cp, cesium.WithPointerLog())
		expectSamples(ctx, re, idx, 0, 8192)
		expectSamples(ctx, re, data, 5000, 8192)
	})
	DescribeTable(
		"Should keep a clock suffix that another key uses",
		func(ctx SpecContext, reopen bool, kept ...int) {
			session(ctx, 0, 3, data)
			session(ctx, 3, 2, text)
			tear(fs, data, 24, true)
			re := db
			if reopen {
				re = mustOpenDBOnFS(
					ctx,
					image(fs),
					cesium.WithPointerLog(),
					cesium.WithReadsChecked(),
				)
			} else {
				Expect(open(ctx, 10, data).Close(ctx)).To(Succeed())
			}
			fr := MustSucceed(re.Read(ctx, telem.TimeRangeMax, idx, data, text))
			Expect(fr.Get(data).Len()).To(BeZero())
			Expect(fr.Get(text).Len()).To(Equal(int64(2)))
			stamps := make([]telem.TimeStamp, 0, fr.Get(idx).Len())
			for _, s := range fr.Get(idx).Series {
				stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
			}
			want := make([]telem.TimeStamp, 0, len(kept))
			for _, i := range kept {
				want = append(want, stamp(i))
			}
			Expect(stamps).To(Equal(want))
		},
		Entry("on an unclean open, which replays the Commit of the clock", true, 3, 4),
		Entry(
			"at takeover, where no replayed Commit links the clock",
			false,
			0, 1, 2, 3, 4,
		),
	)
	Describe("A torn key that is not a clock", func() {
		var late cesium.ChannelKey
		BeforeEach(func(ctx SpecContext) {
			late = GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key: late, Index: idx, DataType: telem.Int64T,
			})).To(Succeed())
		})
		backfill := func(ctx context.Context, first, n int) {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{late},
				Clock:    idx,
				Start:    stamp(first),
			}))
			values := make([]int64, n)
			for i := range values {
				values[i] = int64(first + i)
			}
			MustSucceed2(
				w.Write(ctx, telem.UnaryFrame(late, telem.NewSeries(values)), nil),
			)
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
		}
		reopen := func(ctx context.Context, end int64) (*cesium.DB, []error) {
			GinkgoHelper()
			cp := image(fs)
			tear(cp, late, end, true)
			var reported []error
			re := DeferCloseContext(openDBOnFS(
				ctx,
				cp,
				cesium.WithPointerLog(),
				cesium.WithErrorHandler(func(err error) {
					reported = append(reported, err)
				}),
			))
			return re, reported
		}
		It(
			"Should keep the samples of the clock and of other keys",
			func(ctx SpecContext) {
				session(ctx, 0, 100, data)
				backfill(ctx, 0, 100)
				re, reported := reopen(ctx, 800)
				expectSamples(ctx, re, late, 0, 0)
				expectSamples(ctx, re, idx, 0, 100)
				expectSamples(ctx, re, data, 0, 100)
				Expect(reported).To(ConsistOf(SatisfyAll(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring("dropped the samples of key %d", late)),
					Not(
						MatchError(
							ContainSubstring("dropped the samples of key %d ", idx),
						),
					),
					Not(
						MatchError(
							ContainSubstring("dropped the samples of key %d ", data),
						),
					),
				)))
			},
		)
		It(
			"Should keep the first of two linked Commits of a writer in the clock when "+
				"the second tears",
			func(ctx SpecContext) {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{idx, late},
					Clock:    idx,
					Start:    stamp(0),
				}))
				for c := range 2 {
					stamps := make([]telem.TimeStamp, 12000)
					values := make([]int64, len(stamps))
					for i := range stamps {
						stamps[i], values[i] = stamp(c*12000+i), int64(c*12000+i)
					}
					MustSucceed2(w.Write(ctx, telem.MultiFrame(
						[]cesium.ChannelKey{idx, late},
						[]telem.Series{
							telem.NewSeries(stamps),
							telem.NewSeries(values),
						},
					), nil))
					MustSucceed2(w.Commit(ctx, nil))
				}
				Expect(w.Sync(ctx)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
				// The cut starts at the last full 64 KiB block: 8192 samples into the
				// second Commit.
				re, _ := reopen(ctx, 192008)
				expectSamples(ctx, re, late, 0, 16384)
				expectSamples(ctx, re, idx, 0, 16384)
			},
		)
		It(
			"Should keep the other key of a backfill of two keys when one tears",
			func(ctx SpecContext) {
				other := GenerateChannelKey()
				Expect(db.CreateChannel(ctx, cesium.Channel{
					Key: other, Index: idx, DataType: telem.Int64T,
				})).To(Succeed())
				session(ctx, 0, 100, data)
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{late, other},
					Clock:    idx,
					Start:    stamp(0),
				}))
				values := make([]int64, 100)
				for i := range values {
					values[i] = int64(i)
				}
				MustSucceed2(w.Write(ctx, telem.MultiFrame(
					[]cesium.ChannelKey{late, other},
					[]telem.Series{telem.NewSeries(values), telem.NewSeries(values)},
				), nil))
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Sync(ctx)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
				re, _ := reopen(ctx, 800)
				expectSamples(ctx, re, late, 0, 0)
				expectSamples(ctx, re, other, 0, 100)
				expectSamples(ctx, re, idx, 0, 100)
				expectSamples(ctx, re, data, 0, 100)
			},
		)
		It(
			"Should cut the other keys only over the Commits that held the clock",
			func(ctx SpecContext) {
				session(ctx, 0, 100, data)
				backfill(ctx, 0, 100)
				session(ctx, 100, 100, late)
				re, _ := reopen(ctx, 1600)
				expectSamples(ctx, re, late, 0, 0)
				expectSamples(ctx, re, idx, 0, 100)
				expectSamples(ctx, re, data, 0, 100)
			},
		)
	})
	It(
		"Should check a tear before the first commit after a clean reopen",
		func(ctx SpecContext) {
			session(ctx, 0, 3, data)
			session(ctx, 3, 2)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			re := mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
			w := MustSucceed(re.OpenWriter(ctx, cesium.WriterConfig{
				Clock: idx, Channels: []cesium.ChannelKey{data}, Start: stamp(3),
			}))
			MustSucceed2(
				w.Write(ctx, telem.UnaryFrame(data, telem.NewSeriesV(int64(3))), nil),
			)
			cp := image(fs)
			Expect(w.Close(ctx)).To(Succeed())
			tear(cp, data, 32, false)
			var reports []error
			after := openDBOnFS(
				ctx,
				cp,
				cesium.WithPointerLog(),
				cesium.WithReadsChecked(),
				cesium.WithErrorHandler(
					func(err error) { reports = append(reports, err) },
				),
			)
			Expect(reports).To(ConsistOf(MatchError(place.ErrCorrupt)))
			Expect(
				after.Read(ctx, telem.TimeRangeMax, data),
			).Error().
				To(MatchError(place.ErrCorrupt))
			expectSamples(ctx, after, idx, 0, 5)
			second := mustOpenDBOnFS(ctx, image(cp), cesium.WithPointerLog())
			Expect(after.Close(ctx)).To(Succeed())
			fr := MustSucceed(second.Read(ctx, telem.TimeRangeMax, data))
			Expect(fr.Get(data).Len()).To(Equal(int64(3)))
		},
	)
	It(
		"Should cut every key over a replayed Commit at a takeover after a clean reopen",
		func(ctx SpecContext) {
			session(ctx, 0, 3, data)
			session(ctx, 3, 2)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			tear(fs, data, 24, true)
			re := mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
			w := MustSucceed(re.OpenWriter(ctx, cesium.WriterConfig{
				Clock: idx, Channels: []cesium.ChannelKey{idx, data}, Start: stamp(5),
			}))
			Expect(w.Close(ctx)).To(Succeed())
			expectSamples(ctx, re, data, 0, 0)
			expectSamples(ctx, re, idx, 3, 5)
		},
	)
	It(
		"Should keep data on its second clock when the first tears",
		func(ctx SpecContext) {
			session(ctx, 0, 3, data)
			session(ctx, 3, 2)
			first := idx
			idx = GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key: idx, IsIndex: true, DataType: telem.TimestampT,
			})).To(Succeed())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			setIndex(fs, data, idx)
			db = mustOpenDBOnFS(ctx, fs, cesium.WithPointerLog())
			session(ctx, 3, 2, data)
			cp := image(fs)
			tear(cp, first, 40, true)
			re := mustOpenDBOnFS(ctx, cp, cesium.WithPointerLog())
			expectSamples(ctx, re, first, 0, 0)
			expectSamples(ctx, re, idx, 3, 5)
			expectSamples(ctx, re, data, 3, 5)
		},
	)
	It(
		"Should cut only the torn key on takeover when no replayed Commit links its clock",
		func(ctx SpecContext) {
			session(ctx, 0, 12000, data)
			tear(fs, data, 96004, true)
			Expect(open(ctx, 20000, data).Close(ctx)).To(Succeed())
			expectSamples(ctx, db, idx, 0, 12000)
			expectSamples(ctx, db, data, 0, 8192)
		},
	)
	It("Should keep the samples of each commit that succeeds when the repair of a "+
		"takeover cuts the stamps that the writer wrote data on", func(ctx SpecContext) {
		session(ctx, 0, 12000, data)
		other := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: other, Index: idx, DataType: telem.Int64T,
		})).To(Succeed())
		tear(fs, idx, 96004, true)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    idx,
			Channels: []cesium.ChannelKey{other},
			Start:    stamp(9000),
		}))
		MustSucceed2(w.Write(
			ctx,
			telem.UnaryFrame(other, telem.NewSeriesV[int64](1, 2, 3)),
			nil,
		))
		_, _, writeErr := w.Write(
			ctx,
			telem.MultiFrame(
				[]cesium.ChannelKey{idx, other},
				[]telem.Series{
					telem.NewSeriesV(stamp(20000), stamp(20001)),
					telem.NewSeriesV[int64](4, 5),
				},
			),
			nil,
		)
		_, _, commitErr := w.Commit(ctx, nil)
		if refused := cmp.Or(writeErr, commitErr); refused != nil {
			Expect(w.Close(ctx)).To(MatchError(refused))
			return
		}
		Expect(w.Close(ctx)).To(Succeed())
		fr := MustSucceed(db.Read(
			ctx,
			telem.TimeRange{Start: stamp(20000), End: stamp(20002)},
			idx,
			other,
		))
		Expect(fr.Get(idx).Len()).To(Equal(int64(2)))
		Expect(fr.Get(other).Len()).To(Equal(int64(2)))
	})

	It("Should refuse the clock to a writer whose commits lie on the stamps that the "+
		"repair of the takeover cuts", func(ctx SpecContext) {
		session(ctx, 0, 12000, data)
		other := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key: other, Index: idx, DataType: telem.Int64T,
		})).To(Succeed())
		tear(fs, idx, 96004, true)
		w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Clock:    idx,
			Channels: []cesium.ChannelKey{other},
			Start:    stamp(9000),
		}))
		MustSucceed2(w.Write(
			ctx,
			telem.UnaryFrame(other, telem.NewSeriesV[int64](1, 2, 3)),
			nil,
		))
		refused := SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				"which holds the stamps of samples that the writer committed",
			)),
		)
		Expect(w.Write(
			ctx,
			telem.MultiFrame(
				[]cesium.ChannelKey{idx, other},
				[]telem.Series{
					telem.NewSeriesV(stamp(20000), stamp(20001)),
					telem.NewSeriesV[int64](4, 5),
				},
			),
			nil,
		)).Error().To(refused)
		Expect(w.Close(ctx)).To(refused)
		expectSamples(ctx, db, other, 0, 3)
	})

	It("Should cut the clock when a writer of data against its stamps takes it",
		func(ctx SpecContext) {
			session(ctx, 0, 12000, data)
			other := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key: other, Index: idx, DataType: telem.Int64T,
			})).To(Succeed())
			tear(fs, idx, 96004, true)
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Clock:    idx,
				Channels: []cesium.ChannelKey{other},
				Start:    stamp(0),
			}))
			MustSucceed2(w.Write(
				ctx,
				telem.UnaryFrame(other, telem.NewSeriesV[int64](1, 2, 3)),
				nil,
			))
			MustSucceed2(w.Write(
				ctx,
				telem.MultiFrame(
					[]cesium.ChannelKey{idx, other},
					[]telem.Series{
						telem.NewSeriesV(stamp(20000), stamp(20001)),
						telem.NewSeriesV[int64](4, 5),
					},
				),
				nil,
			))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			expectSamples(ctx, db, idx, 0, 8194)
			expectSamples(ctx, db, data, 0, 8192)
			expectSamples(ctx, db, other, 0, 5)
		},
	)
	It(
		"Should remove both sides of a delete before cutting the clock",
		func(ctx SpecContext) {
			session(ctx, 0, 9, data)
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{data},
				telem.TimeRange{Start: stamp(3), End: stamp(6)})).To(Succeed())
			tear(fs, idx, 72, true)
			session(ctx, 10, 2, data)
			again := mustOpenDBOnFS(ctx, image(fs), cesium.WithPointerLog())
			for _, d := range []*cesium.DB{db, again} {
				expectSamples(ctx, d, data, 10, 12)
				expectSamples(ctx, d, idx, 10, 12)
			}
		},
	)
	It(
		"Should keep a read open across a refused write and a retry",
		func(ctx SpecContext) {
			session(ctx, 0, 3, data)
			cp := image(fs)
			tear(cp, data, 24, true)
			fault := &restartFaultFS{
				FS:      cp,
				name:    log.Name(1),
				fault:   errors.New("write refused"),
				refused: true,
			}
			clock := timetestutil.NewClock(time.Now())
			reported := make(chan error, 8)
			re := mustOpenDBOnFS(
				ctx,
				fault,
				cesium.WithPointerLog(),
				cesium.WithClock(clock),
				cesium.WithErrorHandler(func(err error) { reported <- err }),
			)
			Expect(reported).To(Receive(MatchError(place.ErrCorrupt)))
			Expect(reported).To(Receive(MatchError(fault.fault)))
			keys := []cesium.ChannelKey{idx, data}
			iter := MustOpen(
				re.OpenIterator(
					cesium.IteratorConfig{
						Bounds:   telem.TimeRangeMax,
						Channels: []cesium.ChannelKey{idx},
					},
				),
			)
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			cfg := cesium.WriterConfig{Clock: idx, Channels: keys, Start: stamp(10)}
			Expect(re.OpenWriter(ctx, cfg)).Error().To(MatchError(fault.fault))
			Expect(
				re.DeleteTimeRange(ctx, keys, telem.TimeRangeMax),
			).To(MatchError(fault.fault))
			Expect(re.Delete(keys)).To(MatchError(fault.fault))
			Eventually(clock.Pending).Should(Equal(1))
			clock.Advance(time.Second)
			Eventually(reported).Should(Receive(SatisfyAll(
				MatchError(ContainSubstring("short segment")),
				MatchError(ContainSubstring("dropped the samples of key %d", data)),
				MatchError(ContainSubstring("dropped the samples of key %d", idx)),
			)))
			w := MustSucceed(re.OpenWriter(ctx, cfg))
			Expect(w.Close(ctx)).To(Succeed())
			expectSamples(ctx, re, idx, 0, 0)
			Expect(iter.Next(ctx, cesium.AutoSpan)).To(BeTrue())
			Expect(iter.Value().Get(idx).Len()).To(Equal(int64(3)))
			Expect(iter.Error()).To(Succeed())
			clock.Advance(time.Second)
			Expect(reported).ToNot(Receive())
		},
	)
})
