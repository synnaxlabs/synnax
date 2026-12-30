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
	"bytes"
	"context"
	"encoding/binary"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("The end of a clock with no channel", func() {
	var (
		fs          xfs.FS
		db          *cesium.DB
		lease       *clockLease
		stop        func()
		opts        []cesium.Option
		idx, d1, d2 cesium.ChannelKey
	)
	start := func(ctx SpecContext, extra ...cesium.Option) {
		GinkgoHelper()
		db = DeferCloseContext(openDBOnFS(ctx, fs, append([]cesium.Option{
			cesium.WithClockKeys(lease.take),
		}, append(opts, extra...)...)...))
		db.SetRecordedClocks([]cesium.ChannelKey{idx})
		stop = StartRun(db.Run)
	}
	shut := func(ctx SpecContext) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	}
	BeforeEach(func() {
		fs, lease, opts = xfs.NewMem(), &clockLease{}, nil
	})
	JustBeforeEach(func(ctx SpecContext) {
		idx, d1, d2 = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		start(ctx)
	})
	// open opens a writer of one group of keys, from the second at.
	open := func(
		ctx SpecContext,
		at telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Groups: []cesium.Group{{Keys: keys}},
			Types: testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: d1, Index: idx, DataType: telem.Int64T},
				testutil.Channel{Key: d2, Index: idx, DataType: telem.Int64T},
			),
			Start: at * telem.SecondTS,
		}))
	}
	// frame holds the stamps of seconds under clock, and the seconds as the samples of
	// each of keys.
	frame := func(
		clock cesium.ChannelKey,
		seconds []telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) cesium.Frame {
		samples := make([]int64, len(seconds))
		for i, s := range seconds {
			samples[i] = int64(s)
		}
		series := make([]telem.Series, 0, 1+len(keys))
		series = append(series, telem.NewSeriesSecondsTSV(seconds...))
		for range keys {
			series = append(series, telem.NewSeriesV(samples...))
		}
		return telem.MultiFrame(append([]cesium.ChannelKey{clock}, keys...), series)
	}
	seconds := func(s ...telem.TimeStamp) []telem.TimeStamp { return s }
	// wrote commits the samples of seconds to keys on the clock that the open picks,
	// and returns that clock.
	wrote := func(
		ctx SpecContext,
		at []telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) cesium.ChannelKey {
		GinkgoHelper()
		w := open(ctx, at[0], keys...)
		mustWrite(ctx, w, frame(w.Clocks()[0], at, keys...))
		mustCommit(ctx, w)
		Expect(w.Close(ctx)).To(Succeed())
		return w.Clocks()[0]
	}
	values := func(ctx SpecContext, key cesium.ChannelKey) []int64 {
		GinkgoHelper()
		return readValues[int64](ctx, db, key)
	}
	// clockSize returns the size of the stamps of clock, or false when the DB does not
	// list clock, or lists it in a delete.
	clockSize := func(clock cesium.ChannelKey) (telem.Size, bool) {
		GinkgoHelper()
		for _, k := range MustSucceed(db.Keys()) {
			if k.Key == clock && !k.Deleted {
				return k.Size, true
			}
		}
		return 0, false
	}
	isClock := func(clock cesium.ChannelKey) bool {
		_, ok := clockSize(clock)
		return ok
	}
	sizeOf := func(clock cesium.ChannelKey) telem.Size {
		GinkgoHelper()
		return MustBeOK(clockSize(clock))
	}
	gone := func(clock cesium.ChannelKey) {
		GinkgoHelper()
		Eventually(func() (bool, error) {
			return fs.Exists(channelKeyToPath(clock))
		}).WithTimeout(EventuallyTimeout).Should(BeFalse())
		Expect(isClock(clock)).To(BeFalse())
	}
	clocksOf := func(
		ctx SpecContext,
		tr telem.TimeRange,
		keys ...cesium.ChannelKey,
	) []cesium.ChannelKey {
		GinkgoHelper()
		return MustSucceed(db.Clocks(ctx, keys, tr))
	}
	// deleteWithClocks deletes keys and the clocks that Clocks returns for them, in one
	// call, as the Core does.
	deleteWithClocks := func(ctx SpecContext, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		clocks := clocksOf(ctx, telem.TimeRange{}, keys...)
		Expect(db.Delete(append(keys, clocks...))).To(Succeed())
	}
	// deleteRange deletes tr from keys, with the clocks that Clocks returns for them.
	deleteRange := func(
		ctx SpecContext,
		tr telem.TimeRange,
		keys ...cesium.ChannelKey,
	) {
		GinkgoHelper()
		clocks := clocksOf(ctx, tr, keys...)
		Expect(db.DeleteTimeRange(ctx, keys, clocks, tr)).To(Succeed())
	}

	Describe("A delete of channels", func() {
		It("Should keep the clock while a key uses it, and end it with its last key",
			func(ctx SpecContext) {
				clock := wrote(ctx, seconds(10, 11, 12), d1, d2)
				Expect(clocksOf(ctx, telem.TimeRange{}, d1)).To(BeEmpty())
				deleteWithClocks(ctx, d1)
				Expect(values(ctx, d2)).To(Equal([]int64{10, 11, 12}))
				Expect(isClock(clock)).To(BeTrue())
				Expect(clocksOf(ctx, telem.TimeRange{}, d2)).
					To(Equal([]cesium.ChannelKey{clock}))
				deleteWithClocks(ctx, d2)
				gone(clock)
				for _, key := range []cesium.ChannelKey{d1, d2} {
					Eventually(func() (bool, error) {
						return fs.Exists(channelKeyToPath(key))
					}).WithTimeout(EventuallyTimeout).Should(BeFalse())
				}
			})

		It("Should end the clock while a read holds its segment, and remove its "+
			"files once the read ends", func(ctx SpecContext) {
			clock := wrote(ctx, seconds(10, 11), d1, d2)
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{d2},
				Timed:    []cesium.ChannelKey{d2},
			}))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			Expect(iter.NextChunks(ctx, cesium.AutoSpan, func(cesium.Frame) error {
				deleteWithClocks(ctx, d1, d2)
				Expect(isClock(clock)).To(BeFalse())
				return nil
			})).To(BeTrue())
			Expect(iter.Close()).To(Succeed())
			gone(clock)
		})

		It("Should keep the clock while a writer of a kept key claims it after "+
			"Clocks answers", func(ctx SpecContext) {
			clock := wrote(ctx, seconds(10, 11), d1)
			Expect(clocksOf(ctx, telem.TimeRange{}, d1)).
				To(Equal([]cesium.ChannelKey{clock}))
			w := open(ctx, 20, d1, d2)
			Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{clock}))
			Expect(db.Delete([]cesium.ChannelKey{d1, clock})).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Consistently(func() bool { return isClock(clock) }).
				WithTimeout(300 * time.Millisecond).
				Should(BeTrue())
			Expect(MustSucceed(db.Keys())).ToNot(ContainElement(SatisfyAll(
				HaveField("Key", clock),
				HaveField("Deleted", true),
			)))
		})

		It("Should end the clock after a crash once the entry is durable, with no "+
			"report", func(ctx SpecContext) {
			shut(ctx)
			disk := MustSucceed(fault.New(fault.Config{}))
			fs = disk
			start(ctx)
			clock := wrote(ctx, seconds(10, 11), d1, d2)
			iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{d2},
				Timed:    []cesium.ChannelKey{d2},
			}))
			Expect(iter.SeekFirst(ctx)).To(BeTrue())
			var image *fault.FS
			Expect(iter.NextChunks(ctx, cesium.AutoSpan, func(cesium.Frame) error {
				deleteWithClocks(ctx, d1, d2)
				image = MustSucceed(disk.Crash(fault.CrashConfig{
					DataSurvivalRate:  1,
					EntrySurvivalRate: 1,
				}))
				return nil
			})).To(BeTrue())
			Expect(iter.Close()).To(Succeed())
			shut(ctx)
			fs = image
			errs := make(chan error, 4)
			start(ctx, cesium.WithErrorHandler(func(err error) { errs <- err }))
			gone(clock)
			Expect(errs).ToNot(Receive())
		})

		It("Should leave a clock that another key still uses, with no error",
			func(ctx SpecContext) {
				clock := wrote(ctx, seconds(10, 11), d1, d2)
				Expect(db.Delete([]cesium.ChannelKey{clock})).To(Succeed())
				Expect(isClock(clock)).To(BeTrue())
				Expect(values(ctx, d2)).To(Equal([]int64{10, 11}))
				deleteWithClocks(ctx, d1, d2)
				gone(clock)
			})

		Describe("While a delete of a time range is in flight", func() {
			var hold *holdFS
			BeforeEach(func() {
				hold = &holdFS{FS: xfs.NewMem()}
				fs = hold
			})

			It("Should begin again when another delete gives one of its keys an "+
				"intent while it waits, and end the clock", func(ctx SpecContext) {
				clock := wrote(ctx, seconds(10, 11), d1, d2)
				tr := telem.NewRangeSeconds(10, 12)
				hold.hold(binary.LittleEndian.AppendUint64(
					binary.LittleEndian.AppendUint64(nil, uint64(tr.Start)),
					uint64(tr.End),
				))
				DeferCleanup(hold.unhold)
				ranged := make(chan error, 1)
				go func() {
					ranged <- db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{d2},
						[]cesium.ChannelKey{clock},
						tr,
					)
				}()
				Eventually(hold.waiting).Should(Receive())
				deleted := make(chan error, 1)
				go func() { deleted <- db.Delete([]cesium.ChannelKey{d1, clock}) }()
				Consistently(deleted, 100*time.Millisecond).ShouldNot(Receive())
				// The intent of d1 changes the keys of the waiting delete. It holds
				// the DB lock until its entry, behind the held one, is durable.
				only := make(chan error, 1)
				go func() { only <- db.Delete([]cesium.ChannelKey{d1}) }()
				Consistently(only, 100*time.Millisecond).ShouldNot(Receive())
				hold.unhold()
				Eventually(ranged).Should(Receive(BeNil()))
				Eventually(only).Should(Receive(BeNil()))
				Eventually(deleted).Should(Receive(BeNil()))
				Eventually(func() (bool, error) {
					return fs.Exists(channelKeyToPath(d1))
				}).WithTimeout(EventuallyTimeout).Should(BeFalse())
				gone(clock)
			})
		})

		Describe("With records in parts", func() {
			var (
				clock *timetestutil.Clock
				taken *heads
			)
			BeforeEach(func() {
				clock = timetestutil.NewClock(
					time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
				)
				var watch cesium.Option
				watch, taken = watchHeads()
				opts = []cesium.Option{
					cesium.WithClock(clock),
					cesium.WithPartSize(telem.Byte),
					watch,
				}
			})

			It("Should keep a clock whose only other user is in a part",
				func(ctx SpecContext) {
					stamps := wrote(ctx, seconds(10, 11), d1, d2)
					// The open segment of w keeps the clock in memory, while the
					// switches move the only record of d2 on it to a part.
					w := open(ctx, 20, d1)
					Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{stamps}))
					mustWrite(ctx, w, frame(stamps, seconds(20, 21), d1))
					mustCommit(ctx, w)
					switchTwice(clock, taken)
					Expect(w.Close(ctx)).To(Succeed())
					Expect(clocksOf(ctx, telem.TimeRange{}, d1)).To(BeEmpty())
					Expect(db.Delete([]cesium.ChannelKey{d1, stamps})).To(Succeed())
					Eventually(func() (bool, error) {
						return fs.Exists(channelKeyToPath(d1))
					}).WithTimeout(EventuallyTimeout).Should(BeFalse())
					Expect(values(ctx, d2)).To(Equal([]int64{10, 11}))
					Expect(isClock(stamps)).To(BeTrue())
					Expect(clocksOf(ctx, telem.TimeRange{}, d2)).
						To(Equal([]cesium.ChannelKey{stamps}))
					deleteWithClocks(ctx, d2)
					gone(stamps)
				})

			It("Should not cut a clock that no key of the delete uses in the range",
				func(ctx SpecContext) {
					stampsA := wrote(ctx, seconds(10, 11), d1)
					stampsB := wrote(ctx, seconds(10, 11), d2)
					Expect(stampsB).ToNot(Equal(stampsA))
					// The open segment of w keeps stampsB in memory, while the
					// switches move the first records of d1 and d2 to parts.
					w := open(ctx, 20, d2)
					Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{stampsB}))
					mustWrite(ctx, w, frame(stampsB, seconds(20, 21), d2))
					mustCommit(ctx, w)
					switchTwice(clock, taken)
					Expect(w.Close(ctx)).To(Succeed())
					tr := telem.NewRangeSeconds(10, 12)
					// The stamps of stampsB in tr then have no user.
					Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{d2}, nil, tr)).
						To(Succeed())
					before := sizeOf(stampsB)
					Expect(db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{d1},
						[]cesium.ChannelKey{stampsA, stampsB},
						tr,
					)).To(Succeed())
					Expect(values(ctx, d1)).To(BeEmpty())
					Expect(values(ctx, d2)).To(Equal([]int64{20, 21}))
					Expect(sizeOf(stampsB)).To(Equal(before))
				})

			Describe("While a part cannot be read", func() {
				var (
					disk   *FaultyFS
					faults chan error
				)
				BeforeEach(func() {
					disk = WrapFaultyFS(xfs.NewMem())
					fs = disk
					faults = make(chan error, 64)
					opts = append(opts, cesium.WithErrorHandler(func(err error) {
						select {
						case faults <- err:
						default:
						}
					}))
				})
				// failParts fails each read of a part that the root holds.
				failParts := func() {
					GinkgoHelper()
					var parts []string
					for _, info := range MustSucceed(disk.List("")) {
						if strings.HasSuffix(info.Name(), ".part") {
							parts = append(parts, info.Name())
						}
					}
					Expect(parts).ToNot(BeEmpty())
					disk.SetOptions(WithFailReadAt(parts...))
				}

				It("Should report it, leave out the clock that only the part shows "+
					"unused, and refuse a delete of a key whose kind only the part "+
					"shows until the part reads again",
					func(ctx SpecContext) {
						stamps := wrote(ctx, seconds(10, 11), d1, d2)
						// The open segment of w keeps the clock in memory, while the
						// switches move the only record of d2 on it to a part.
						w := open(ctx, 20, d1)
						mustWrite(ctx, w, frame(stamps, seconds(20, 21), d1))
						mustCommit(ctx, w)
						switchTwice(clock, taken)
						Expect(w.Close(ctx)).To(Succeed())
						failParts()
						keys := []cesium.ChannelKey{d1, d2}
						Expect(clocksOf(ctx, telem.TimeRange{}, keys...)).To(BeEmpty())
						Eventually(faults).Should(Receive(SatisfyAll(
							MatchError(ErrFault),
							MatchError(ContainSubstring("users of clock")),
						)))
						// A clock that only the part names keys of could lose their
						// stamps in a delete as a data key.
						Expect(db.Delete(keys)).To(MatchError(ErrFault))
						for _, key := range keys {
							Expect(db.Keys()).To(ContainElement(SatisfyAll(
								HaveField("Key", key),
								HaveField("Deleted", false),
							)))
						}
						disk.SetOptions()
						Expect(db.Delete(keys)).To(Succeed())
						for _, key := range keys {
							Expect(db.Keys()).ToNot(ContainElement(SatisfyAll(
								HaveField("Key", key),
								HaveField("Deleted", false),
							)))
						}
						Expect(isClock(stamps)).To(BeTrue())
					})

				It("Should find the clock of a range that memory shows, with no read "+
					"of a part", func(ctx SpecContext) {
					stamps := wrote(ctx, seconds(10, 11), d1, d2)
					w := open(ctx, 20, d1)
					mustWrite(ctx, w, frame(stamps, seconds(20, 21), d1))
					mustCommit(ctx, w)
					switchTwice(clock, taken)
					Expect(w.Close(ctx)).To(Succeed())
					failParts()
					tr := telem.NewRangeSeconds(20, 22)
					Expect(clocksOf(ctx, tr, d1)).
						To(Equal([]cesium.ChannelKey{stamps}))
					Expect(faults).ToNot(Receive())
				})
			})
		})
	})

	Describe("A delete of a time range", func() {
		Describe("While the Seal of a segment that it empties is not durable", func() {
			var hold *holdFS
			BeforeEach(func() {
				hold = &holdFS{FS: xfs.NewMem()}
				fs = hold
			})

			It("Should remove the clock once the Seal frees the segment",
				func(ctx SpecContext) {
					clock := wrote(ctx, seconds(10, 11), d1)
					// The header of a Seal record: its type, then its size.
					hold.hold([]byte{4, 0, 0, 0, 16, 0, 0, 0})
					DeferCleanup(hold.unhold)
					deleteRange(ctx, telem.NewRangeSeconds(0, 30), d1)
					Eventually(hold.waiting).Should(Receive())
					Consistently(func() (bool, error) {
						return fs.Exists(channelKeyToPath(clock))
					}, 200*time.Millisecond).Should(BeTrue())
					hold.unhold()
					gone(clock)
				})
		})

		It("Should end all of the clock when no key uses it after the delete",
			func(ctx SpecContext) {
				clock := wrote(ctx, seconds(10, 11), d1, d2)
				wrote(ctx, seconds(20, 21), d1)
				deleteWithClocks(ctx, d1)
				Expect(values(ctx, d2)).To(Equal([]int64{10, 11}))
				deleteRange(ctx, telem.NewRangeSeconds(10, 12), d2)
				Expect(values(ctx, d2)).To(BeEmpty())
				gone(clock)
			})

		It("Should keep the stamps that another key uses, and cut the rest",
			func(ctx SpecContext) {
				clock := wrote(ctx, seconds(10, 11), d1, d2)
				Expect(wrote(ctx, seconds(12, 13), d1)).To(Equal(clock))
				before := sizeOf(clock)
				Expect(clocksOf(ctx, telem.NewRangeSeconds(10, 14), d1)).
					To(Equal([]cesium.ChannelKey{clock}))
				deleteRange(ctx, telem.NewRangeSeconds(10, 14), d1)
				Expect(values(ctx, d1)).To(BeEmpty())
				Expect(values(ctx, d2)).To(Equal([]int64{10, 11}))
				read := MustSucceed(db.Read(ctx, telem.NewRangeSeconds(11, 12), d2))
				Expect(read.Get(d2).Len()).To(BeEquivalentTo(1))
				Expect(sizeOf(clock)).To(Equal(before / 2))
			})

		It("Should cut two free parts with a used part between them",
			func(ctx SpecContext) {
				clock := wrote(ctx, seconds(10, 11), d1)
				Expect(wrote(ctx, seconds(12, 13), d1, d2)).To(Equal(clock))
				Expect(wrote(ctx, seconds(14, 15), d1)).To(Equal(clock))
				before := sizeOf(clock)
				deleteRange(ctx, telem.NewRangeSeconds(10, 16), d1)
				Expect(values(ctx, d2)).To(Equal([]int64{12, 13}))
				Expect(sizeOf(clock)).To(Equal(before / 3))
			})

		It("Should cut the stamps of several time ranges and keep those between them",
			func(ctx SpecContext) {
				clock := wrote(ctx, seconds(10, 11, 12, 13, 14, 15), d1)
				Expect(wrote(ctx, seconds(20, 21), d1, d2)).To(Equal(clock))
				before := sizeOf(clock)
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{d1},
					[]cesium.ChannelKey{clock},
					secondTimes(10, 12, 14, 16, 20, 21)...,
				)).To(Succeed())
				Expect(values(ctx, d1)).To(Equal([]int64{12, 13, 21}))
				Expect(values(ctx, d2)).To(Equal([]int64{20, 21}))
				Expect(sizeOf(clock)).To(Equal(before / 2))
				read := MustSucceed(db.Read(ctx, telem.NewRangeSeconds(13, 14), d1))
				Expect(read.Get(d1).Len()).To(BeEquivalentTo(1))
			})

		It("Should end a clock with no sample left between several time ranges",
			func(ctx SpecContext) {
				clock := wrote(ctx, seconds(10, 11, 12, 13), d1)
				half := 500 * telem.MillisecondTS
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{d1},
					[]cesium.ChannelKey{clock},
					(10 * telem.SecondTS).Range(11*telem.SecondTS+half),
					(12*telem.SecondTS - 1).Range(12*telem.SecondTS+half),
					(13*telem.SecondTS - 1).Range(14*telem.SecondTS),
				)).To(Succeed())
				Expect(values(ctx, d1)).To(BeEmpty())
				gone(clock)
			})

		It("Should keep the samples of a live writer that are not durable",
			func(ctx SpecContext) {
				clock := wrote(ctx, seconds(10, 11), d1, d2)
				Expect(wrote(ctx, seconds(12, 13), d1)).To(Equal(clock))
				w := open(ctx, 20, d2)
				Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{clock}))
				mustWrite(ctx, w, frame(clock, seconds(20, 21), d2))
				deleteRange(ctx, telem.NewRangeSeconds(0, 30), d1)
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				Expect(values(ctx, d2)).To(Equal([]int64{10, 11, 20, 21}))
				Expect(isClock(clock)).To(BeTrue())
			})

		It("Should never refuse a clock in clocks, but refuse an index in keys "+
			"that another key uses", func(ctx SpecContext) {
			clock := wrote(ctx, seconds(10, 11), d1, d2)
			before := sizeOf(clock)
			tr := telem.NewRangeSeconds(10, 12)
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{d1},
				[]cesium.ChannelKey{clock},
				tr,
			)).
				To(Succeed())
			Expect(values(ctx, d1)).To(BeEmpty())
			Expect(values(ctx, d2)).To(Equal([]int64{10, 11}))
			Expect(sizeOf(clock)).To(Equal(before))
			index, data := GenerateChannelKey(), GenerateChannelKey()
			db.SetRecordedClocks([]cesium.ChannelKey{idx, index})
			Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
				[]cesium.ChannelKey{index, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11),
					telem.NewSeriesV[int64](1, 2),
				},
			), withIndex(index, data, telem.Int64T)...)).To(Succeed())
			Expect(db.DeleteTimeRange(ctx, []cesium.ChannelKey{index}, nil, tr)).
				To(MatchError(ContainSubstring("cannot delete the timestamps")))
		})

		It("Should end a clock of clocks that no key uses, also when the keys have no "+
			"data in the range", func(ctx SpecContext) {
			clock := wrote(ctx, seconds(10, 11), d1)
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{d1},
				nil,
				telem.NewRangeSeconds(10, 12),
			)).To(Succeed())
			Expect(isClock(clock)).To(BeTrue())
			tr := telem.NewRangeSeconds(20, 30)
			Expect(clocksOf(ctx, tr, d1)).To(BeEmpty())
			Expect(db.DeleteTimeRange(
				ctx,
				[]cesium.ChannelKey{d1},
				[]cesium.ChannelKey{clock},
				tr,
			)).
				To(Succeed())
			gone(clock)
		})

		It("Should remove the files of a clock that it ends while the open segment "+
			"of the key on it has no writer", func(ctx SpecContext) {
			clock := wrote(ctx, seconds(10, 11), d1)
			deleteRange(ctx, telem.NewRangeSeconds(0, 30), d1)
			gone(clock)
		})

		DescribeTable("Should keep a clock that it empties while a writer of several "+
			"groups holds it, and leave no file of it when no sample came",
			func(ctx SpecContext, goesOn bool) {
				emptied := wrote(ctx, seconds(10, 11), d1)
				kept := wrote(ctx, seconds(10, 11), d2)
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Groups: []cesium.Group{
						{Keys: []cesium.ChannelKey{d1}},
						{Keys: []cesium.ChannelKey{d2}},
					},
					Types: map[cesium.ChannelKey]telem.DataType{
						d1: telem.Int64T,
						d2: telem.Int64T,
					},
					Start: 20 * telem.SecondTS,
				}))
				Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{emptied, kept}))
				deleteRange(ctx, telem.NewRangeSeconds(0, 20), d1)
				Expect(values(ctx, d1)).To(BeEmpty())
				Expect(isClock(emptied)).To(BeTrue())
				want := []int64{}
				if goesOn {
					mustWrite(ctx, w, frame(emptied, seconds(20, 21), d1))
					want = []int64{20, 21}
				}
				mustWrite(ctx, w, frame(kept, seconds(20, 21), d2))
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				if !goesOn {
					Eventually(func() []int64 { return segmentSizes(fs, emptied) }).
						Should(BeEmpty())
				}
				for range 2 {
					Expect(isClock(emptied)).To(Equal(goesOn))
					Expect(values(ctx, d1)).To(Equal(want))
					Expect(values(ctx, d2)).To(Equal([]int64{10, 11, 20, 21}))
					shut(ctx)
					start(ctx)
				}
			},
			Entry("with no later sample on that clock", false),
			Entry("with later samples on that clock", true),
		)

		Describe("With its log write held", func() {
			var hold *holdFS
			BeforeEach(func() {
				hold = &holdFS{FS: xfs.NewMem()}
				fs = hold
			})

			It("Should keep a writer of the clock out of a free part until it ends",
				func(ctx SpecContext) {
					clock := wrote(ctx, seconds(10, 11), d1, d2)
					Expect(wrote(ctx, seconds(12, 13), d1)).To(Equal(clock))
					tr := telem.NewRangeSeconds(10, 30)
					hold.hold(binary.LittleEndian.AppendUint64(
						binary.LittleEndian.AppendUint64(nil, uint64(tr.Start)),
						uint64(tr.End),
					))
					DeferCleanup(hold.unhold)
					ranged := make(chan error, 1)
					go func() {
						ranged <- db.DeleteTimeRange(
							ctx,
							[]cesium.ChannelKey{d1},
							[]cesium.ChannelKey{clock},
							tr,
						)
					}()
					Eventually(hold.waiting).Should(Receive())
					opened := make(chan *cesium.Writer, 1)
					go func() {
						defer GinkgoRecover()
						opened <- open(ctx, 20, d2)
					}()
					Consistently(opened, 100*time.Millisecond).ShouldNot(Receive())
					hold.unhold()
					Eventually(ranged).Should(Receive(BeNil()))
					var w *cesium.Writer
					Eventually(opened).Should(Receive(&w))
					Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{clock}))
					mustWrite(ctx, w, frame(clock, seconds(20, 21), d2))
					mustCommit(ctx, w)
					Expect(w.Close(ctx)).To(Succeed())
					Expect(values(ctx, d2)).To(Equal([]int64{10, 11, 20, 21}))
				})
		})

		Describe("With a small log entry", func() {
			var held *heldReadFS
			BeforeEach(func() {
				held = &heldReadFS{FS: fs, state: &heldReadState{}}
				fs = held
				opts = []cesium.Option{
					cesium.WithLogDeleteReserve(log.MinDeleteReserve),
				}
			})

			It("Should cut each free part of the clock, also those that do not fit "+
				"in one entry", func(ctx SpecContext) {
				// d1 holds each stamp from 1 to 2n, and d2 each odd one, so each even
				// stamp is a free part of its own: more than one entry holds.
				n := log.Tombstones(log.EntryLimitAt(log.MinDeleteReserve)) + 100
				all := make([]telem.TimeStamp, 2*n)
				for i := range all {
					all[i] = telem.TimeStamp(i) + 1
				}
				clock := wrote(ctx, all, d1, d2)
				for i := range n {
					Expect(db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{d2},
						nil,
						telem.NewRangeSeconds(2*i+2, 2*i+3),
					)).To(Succeed())
				}
				before := sizeOf(clock)
				deleteRange(ctx, telem.NewRangeSeconds(0, 2*n+1), d1)
				Expect(values(ctx, d1)).To(BeEmpty())
				Expect(values(ctx, d2)).To(HaveLen(n))
				Expect(sizeOf(clock)).To(Equal(before / 2))
			})

			It("Should remove a clock that the first entry ends while a later entry "+
				"of the call is in flight", func(ctx SpecContext) {
				// As in the spec above, the free parts of clock need more than one
				// entry. d3 alone uses ended, so the first entry ends it.
				n := log.Tombstones(log.EntryLimitAt(log.MinDeleteReserve)) + 100
				all := make([]telem.TimeStamp, 2*n)
				for i := range all {
					all[i] = telem.TimeStamp(i) + 1
				}
				clock := wrote(ctx, all, d1, d2)
				for i := range n {
					Expect(db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{d2},
						nil,
						telem.NewRangeSeconds(2*i+2, 2*i+3),
					)).To(Succeed())
				}
				d3, y1, y2 := GenerateChannelKey(), GenerateChannelKey(),
					GenerateChannelKey()
				types := testutil.Types(
					testutil.Channel{
						Key:      idx,
						IsIndex:  true,
						DataType: telem.TimestampT,
					},
					testutil.Channel{Key: d3, Index: idx, DataType: telem.Int64T},
					testutil.Channel{Key: y1, Index: idx, DataType: telem.Int64T},
					testutil.Channel{Key: y2, Index: idx, DataType: telem.Int64T},
				)
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Groups: []cesium.Group{{Keys: []cesium.ChannelKey{d3}}},
					Types:  types,
					Start:  telem.SecondTS,
				}))
				ended := w.Clocks()[0]
				Expect(ended).ToNot(Equal(clock))
				mustWrite(ctx, w, frame(ended, seconds(1, 2), d3))
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				w = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: []cesium.ChannelKey{idx, y1, y2},
					Clock:    idx,
					Types:    types,
					Start:    telem.SecondTS,
				}))
				mustWrite(ctx, w, frame(idx, seconds(1, 2), y1, y2))
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				// The first entry holds the intent of ended. A later entry reads the
				// stamps of clock, and two channel deletes run while it waits: the
				// removal pass of the first takes ended, and the second starts once
				// that pass ends. The marker is the log record of the intent of ended.
				held.hold(
					channelKeyToPath(clock),
					binary.LittleEndian.AppendUint32(
						[]byte{10, 0, 0, 0, 8, 0, 0, 0},
						ended,
					),
					func() {
						for _, key := range []cesium.ChannelKey{y1, y2} {
							deleteKeys(db, key)
						}
					},
				)
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{d1, d3},
					[]cesium.ChannelKey{clock, ended},
					telem.NewRangeSeconds(0, 2*n+1),
				)).To(Succeed())
				Expect(held.state.ran.Load()).To(BeTrue())
				Expect(values(ctx, d1)).To(BeEmpty())
				Expect(values(ctx, d3)).To(BeEmpty())
				gone(ended)
				removed, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				Expect(db.WaitRemoved(removed, []cesium.ChannelKey{ended})).
					To(Succeed())
			})

			It(
				"Should end the clock with an entry when a later entry of the call fails",
				func(ctx SpecContext) {
					// One entry takes a Tombstone of d1 and one of the clock for each
					// of n time ranges, so the one that w holds goes in the next.
					n := log.Tombstones(log.MinDeleteReserve/2) / 2
					at, times := make([]telem.TimeStamp, n), secondTimes(9, 11)
					for i := range at {
						at[i] = telem.TimeStamp(2*i + 100)
						times = append(times, telem.NewRangeSeconds(2*i+100, 2*i+101))
					}
					clock := wrote(ctx, at, d1)
					start := 10 * telem.SecondTS
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{idx, d1},
						Clock:    idx,
						Types: map[cesium.ChannelKey]telem.DataType{
							idx: telem.TimestampT, d1: telem.Int64T,
						},
						Start:   start,
						Bounded: true,
					}))
					Expect(db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{d1},
						[]cesium.ChannelKey{clock},
						times...,
					)).To(matchHeld(d1, start.Range(start+1)))
					Expect(w.Close(ctx)).To(Succeed())
					Expect(values(ctx, d1)).To(BeEmpty())
					gone(clock)
				},
			)
		})

		It("Should report the history change of each key, and none of a clock",
			func(ctx SpecContext) {
				clock := wrote(ctx, seconds(10, 11), d1)
				var (
					mu      sync.Mutex
					changed []cesium.ChannelKey
				)
				DeferCleanup(db.OnHistoryChange(func(
					_ context.Context,
					c cesium.HistoryChange,
				) {
					mu.Lock()
					defer mu.Unlock()
					changed = append(changed, c.Key)
				}))
				deleteRange(ctx, telem.NewRangeSeconds(0, 30), d1)
				gone(clock)
				mu.Lock()
				defer mu.Unlock()
				Expect(changed).To(Equal([]cesium.ChannelKey{d1}))
			})

		It("Should give each of two deletes in flight on one clock its own answer, "+
			"and end the clock", func(ctx SpecContext) {
			clock := wrote(ctx, seconds(10, 11), d1, d2)
			Expect(wrote(ctx, seconds(12, 13), d1)).To(Equal(clock))
			var wg sync.WaitGroup
			for _, key := range []cesium.ChannelKey{d1, d2} {
				wg.Go(func() {
					defer GinkgoRecover()
					deleteRange(ctx, telem.NewRangeSeconds(0, 30), key)
				})
			}
			wg.Wait()
			Expect(values(ctx, d1)).To(BeEmpty())
			Expect(values(ctx, d2)).To(BeEmpty())
			gone(clock)
		})
	})
})

var _ = Describe("Clocks", func() {
	var db *cesium.DB
	BeforeEach(func(ctx SpecContext) {
		db = openDBOnFS(ctx, xfs.NewMem())
	})
	It("Should return no index channel, with or without a time range",
		func(ctx SpecContext) {
			DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
			StartRun(db.Run)
			idx, data := GenerateChannelKey(), GenerateChannelKey()
			Expect(write(ctx, db, 10*telem.SecondTS, telem.MultiFrame(
				[]cesium.ChannelKey{idx, data},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(10, 11, 12),
					telem.NewSeriesV[int64](1, 2, 3),
				},
			), withIndex(idx, data, telem.Int64T)...)).To(Succeed())
			keys := []cesium.ChannelKey{data}
			Expect(db.Clocks(ctx, keys, telem.TimeRange{})).To(BeEmpty())
			Expect(db.Clocks(ctx, keys, telem.NewRangeSeconds(10, 12))).To(BeEmpty())
		})

	It(
		"Should refuse a time range whose start is after its end",
		func(ctx SpecContext) {
			DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
			StartRun(db.Run)
			Expect(db.Clocks(
				ctx,
				nil,
				telem.TimeRange{Start: 2 * telem.SecondTS, End: telem.SecondTS},
			)).Error().To(MatchError(validate.ErrValidation))
		},
	)

	It("Should return the error of an ended context", func(ctx SpecContext) {
		DeferCleanup(func(ctx SpecContext) { Expect(db.Close(ctx)).To(Succeed()) })
		StartRun(db.Run)
		ended, cancel := context.WithCancel(ctx)
		cancel()
		Expect(db.Clocks(ended, nil, telem.TimeRange{})).Error().
			To(MatchError(context.Canceled))
	})

	It("Should refuse a call after Close", func(ctx SpecContext) {
		stop := StartRun(db.Run)
		Expect(db.Clocks(ctx, nil, telem.TimeRange{})).To(BeEmpty())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		Expect(db.Clocks(ctx, nil, telem.TimeRange{})).Error().
			To(MatchError(cesium.ErrDBClosed))
	})
})

// heldReadFS runs a hook once, in the first read of a segment file in a directory
// after a log write that holds a marker.
type heldReadFS struct {
	xfs.FS
	dir   string
	state *heldReadState
}

type heldReadState struct {
	mu     sync.Mutex
	dir    string
	marker []byte
	run    func()
	armed  atomic.Bool
	once   sync.Once
	ran    atomic.Bool
}

// hold runs run in the first read of a segment file in dir after a log write that
// holds marker.
func (f *heldReadFS) hold(dir string, marker []byte, run func()) {
	f.state.mu.Lock()
	defer f.state.mu.Unlock()
	f.state.dir, f.state.marker, f.state.run = dir, marker, run
}

func (f *heldReadFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &heldReadFS{FS: sub, dir: path.Join(f.dir, name), state: f.state}, nil
}

func (f *heldReadFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return file, err
	}
	switch {
	case strings.HasSuffix(name, ".log"):
		return heldLogFile{File: file, state: f.state}, nil
	case strings.HasSuffix(name, ".seg"):
		return heldSegFile{
			File:  file,
			dir:   path.Dir(path.Join(f.dir, name)),
			state: f.state,
		}, nil
	}
	return file, nil
}

type heldLogFile struct {
	xfs.File
	state *heldReadState
}

func (f heldLogFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(p, off)
	f.state.mu.Lock()
	marker := f.state.marker
	f.state.mu.Unlock()
	if marker != nil && bytes.Contains(p, marker) {
		f.state.armed.Store(true)
	}
	return n, err
}

type heldSegFile struct {
	xfs.File
	dir   string
	state *heldReadState
}

func (f heldSegFile) ReadAt(p []byte, off int64) (int, error) {
	f.state.mu.Lock()
	dir, run := f.state.dir, f.state.run
	f.state.mu.Unlock()
	if run != nil && dir == f.dir && f.state.armed.Load() {
		f.state.once.Do(func() {
			run()
			f.state.ran.Store(true)
		})
	}
	return f.File.ReadAt(p, off)
}
