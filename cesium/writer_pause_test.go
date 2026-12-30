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
	"maps"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

// handledErrors keeps the errors that the error handler of a DB gets.
type handledErrors struct {
	mu   sync.Mutex
	errs []error
}

func (h *handledErrors) add(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.errs = append(h.errs, err)
}

func (h *handledErrors) list() []error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.errs)
}

// rootSyncHookFS calls the hook in after the next sync of its root that succeeds.
type rootSyncHookFS struct {
	xfs.FS
	sub   bool
	after *atomic.Pointer[func()]
}

func (f rootSyncHookFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	f.FS, f.sub = sub, f.sub || name != ""
	return f, err
}

func (f rootSyncHookFS) SyncDir(name string) error {
	if err := f.FS.SyncDir(name); err != nil || f.sub || name != "" {
		return err
	}
	if hook := f.after.Swap(nil); hook != nil {
		(*hook)()
	}
	return nil
}

// failSyncFS fails each sync of a file in a directory of the root that fail names, with
// the error that it names.
type failSyncFS struct {
	xfs.FS
	dir  string
	fail *sync.Map
}

func (f failSyncFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	return failSyncFS{FS: sub, dir: path.Join(f.dir, name), fail: f.fail}, err
}

func (f failSyncFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return failSyncFile{File: file, fs: f, name: path.Join(f.dir, name)}, nil
}

type failSyncFile struct {
	xfs.File
	fs   failSyncFS
	name string
}

func (f failSyncFile) Sync() error {
	top, _, _ := strings.Cut(f.name, "/")
	if v, ok := f.fs.fail.Load(top); ok {
		if err, ok := v.(error); ok {
			return err
		}
	}
	return f.File.Sync()
}

var _ = Describe("Pause moves", func() {
	var (
		fs                         xfs.FS
		db                         *cesium.DB
		lease                      *clockLease
		handled                    *handledErrors
		stop                       func()
		idx                        cesium.ChannelKey
		d1, d2, d3, d4, d5, d6, d7 cesium.ChannelKey
		// chTypes holds the data type of each channel that create makes keys for.
		chTypes map[cesium.ChannelKey]telem.DataType
		// next is the second of the next frame that step writes.
		next telem.TimeStamp
	)
	BeforeEach(func() {
		DeferCleanup(func() {
			fs, db, lease, handled, stop = nil, nil, nil, nil, nil
			idx, chTypes = 0, nil
		})
	})
	start := func(ctx SpecContext, opts ...cesium.Option) {
		GinkgoHelper()
		handled = &handledErrors{}
		db = DeferCloseContext(openDBOnFS(ctx, fs, append([]cesium.Option{
			cesium.WithClockKeys(lease.take),
			cesium.WithErrorHandler(handled.add),
		}, opts...)...))
		if idx != 0 {
			db.SetRecordedClocks([]cesium.ChannelKey{idx})
		}
		stop = StartRun(db.Run)
	}
	shut := func(ctx SpecContext) {
		GinkgoHelper()
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	}
	create := func() {
		GinkgoHelper()
		idx = GenerateChannelKey()
		d1, d2, d3, d4 = GenerateChannelKey(), GenerateChannelKey(),
			GenerateChannelKey(), GenerateChannelKey()
		d5, d6, d7 = GenerateChannelKey(), GenerateChannelKey(), GenerateChannelKey()
		chs := make([]testutil.Channel, 0, 8)
		chs = append(
			chs,
			testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
		)
		for _, key := range []cesium.ChannelKey{d1, d2, d3, d4, d5, d6, d7} {
			chs = append(
				chs,
				testutil.Channel{Key: key, Index: idx, DataType: telem.Int64T},
			)
		}
		chTypes = testutil.Types(chs...)
		db.SetRecordedClocks([]cesium.ChannelKey{idx})
	}
	BeforeEach(func(ctx SpecContext) {
		fs, lease, next = xfs.NewMem(), &clockLease{}, 10
	})
	// open opens a writer of one adaptive group of keys from next, with the other
	// settings of cfg.
	open := func(
		ctx SpecContext,
		cfg cesium.WriterConfig,
		keys ...cesium.ChannelKey,
	) *cesium.Writer {
		GinkgoHelper()
		cfg.Types = chTypes
		cfg.Groups = []cesium.Group{{Keys: keys, Adaptive: true}}
		if cfg.Start == 0 {
			cfg.Start = next * telem.SecondTS
		}
		return MustSucceed(db.OpenWriter(ctx, cfg))
	}
	// frameAt holds the stamp of the second at under clock, and the second as the
	// sample of each of keys.
	frameAt := func(
		clock cesium.ChannelKey,
		at telem.TimeStamp,
		keys ...cesium.ChannelKey,
	) cesium.Frame {
		series := make([]telem.Series, 0, 1+len(keys))
		series = append(series, telem.NewSeriesSecondsTSV(at))
		for range keys {
			series = append(series, telem.NewSeriesV(int64(at)))
		}
		return telem.MultiFrame(append([]cesium.ChannelKey{clock}, keys...), series)
	}
	// writeSkip writes the frame of keys at next under the first clock of w with skip,
	// and returns the written frame and the bool of Write.
	writeSkip := func(
		ctx SpecContext,
		w *cesium.Writer,
		skip func(cesium.ChannelKey) bool,
		keys ...cesium.ChannelKey,
	) (cesium.Frame, bool) {
		GinkgoHelper()
		fr := frameAt(w.Clocks()[0], next, keys...)
		next++
		return MustSucceed2(w.Write(ctx, fr, skip))
	}
	// step writes the frame of keys at next under the first clock of w, and returns the
	// written frame.
	step := func(
		ctx SpecContext,
		w *cesium.Writer,
		keys ...cesium.ChannelKey,
	) cesium.Frame {
		GinkgoHelper()
		fr, cut := writeSkip(ctx, w, nil, keys...)
		Expect(cut).To(BeFalse())
		return fr
	}
	// pause writes n pauses of moving: a frame of others, a commit, and a frame of
	// moving and others. It returns the last written frame.
	pause := func(
		ctx SpecContext,
		w *cesium.Writer,
		n int,
		moving []cesium.ChannelKey,
		others ...cesium.ChannelKey,
	) cesium.Frame {
		GinkgoHelper()
		var fr cesium.Frame
		for range n {
			step(ctx, w, others...)
			mustCommit(ctx, w)
			fr = step(ctx, w, append(slices.Clone(moving), others...)...)
		}
		return fr
	}
	keys := func(k ...cesium.ChannelKey) []cesium.ChannelKey { return k }
	// clockOf returns the clock that the one series of key in fr names.
	clockOf := func(fr cesium.Frame, key cesium.ChannelKey) cesium.ChannelKey {
		GinkgoHelper()
		series := fr.Get(key).Series
		Expect(series).To(HaveLen(1))
		return series[0].Clock
	}
	read := func(ctx SpecContext, tr telem.TimeRange, key cesium.ChannelKey) telem.MultiSeries {
		GinkgoHelper()
		return MustSucceed(db.Read(ctx, tr, key)).Get(key)
	}
	values := func(ctx SpecContext, tr telem.TimeRange, key cesium.ChannelKey) []int64 {
		GinkgoHelper()
		series := read(ctx, tr, key).Series
		out := make([]int64, 0, len(series))
		for _, s := range series {
			out = append(out, s.Unmarshal[int64]()...)
		}
		return out
	}
	all := func(ctx SpecContext, key cesium.ChannelKey) []int64 {
		GinkgoHelper()
		return values(ctx, telem.TimeRangeMax, key)
	}

	Describe("With the DB open on memory", func() {
		var refuse *atomic.Bool
		BeforeEach(func(ctx SpecContext) {
			refuse = &atomic.Bool{}
			fs = refuseRootSyncFS{FS: fs, refuse: refuse}
			start(ctx)
			create()
		})

		Describe("A frame of an adaptive group", func() {
			It("Should write a frame that holds some of the keys of the group", func(
				ctx SpecContext,
			) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2)
				step(ctx, w, d1)
				step(ctx, w, d2)
				step(ctx, w, d1, d2)
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				Expect(all(ctx, d1)).To(Equal([]int64{10, 12}))
				Expect(all(ctx, d2)).To(Equal([]int64{11, 12}))
			})

			It("Should fail a frame with a key of the group and no stamps", func(
				ctx SpecContext,
			) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2)
				Expect(w.Write(
					ctx,
					telem.UnaryFrame(d1, telem.NewSeriesV[int64](1)),
					nil,
				)).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						fmt.Sprintf("channel <%d>: needs timestamps", d1),
					)),
					Not(MatchError(ContainSubstring(fmt.Sprintf("channel <%d>", d2)))),
				))
				Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
			})

			It("Should store nothing for a frame with only the stamps", func(
				ctx SpecContext,
			) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2)
				Expect(step(ctx, w).Count()).To(BeZero())
				step(ctx, w, d1)
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				Expect(all(ctx, d1)).To(Equal([]int64{11}))
			})

			DescribeTable(
				"Should commit nothing after a write that skips each key of its frame, "+
					"then commit the samples before it on the next commit",
				func(ctx SpecContext, both bool) {
					w := open(ctx, cesium.WriterConfig{}, d1, d2)
					step(ctx, w, d1, d2)
					Expect(mustCommit(ctx, w)).To(Equal(10*telem.SecondTS + 1))
					step(ctx, w, d1, d2)
					held := keys(d1)
					if both {
						held = keys(d1, d2)
					}
					fr, skipped := writeSkip(ctx, w, func(k cesium.ChannelKey) bool {
						return slices.Contains(held, k)
					}, held...)
					Expect(skipped).To(BeTrue())
					Expect(fr.Count()).To(BeZero())
					Expect(mustCommit(ctx, w)).To(Equal(10*telem.SecondTS + 1))
					Expect(all(ctx, d1)).To(Equal([]int64{10}))
					Expect(all(ctx, d2)).To(Equal([]int64{10}))
					Expect(mustCommit(ctx, w)).To(Equal(11*telem.SecondTS + 1))
					Expect(all(ctx, d1)).To(Equal([]int64{10, 11}))
					Expect(all(ctx, d2)).To(Equal([]int64{10, 11}))
					Expect(w.Close(ctx)).To(Succeed())
				},
				Entry("with each key of the group in the frame", true),
				Entry("with one key of the group in the frame", false),
			)

			It(
				"Should commit at once when a write lands after one that skips each key "+
					"of its frame",
				func(ctx SpecContext) {
					w := open(ctx, cesium.WriterConfig{}, d1, d2)
					_, skipped := writeSkip(ctx, w, func(cesium.ChannelKey) bool {
						return true
					}, d1, d2)
					Expect(skipped).To(BeTrue())
					step(ctx, w, d1)
					Expect(mustCommit(ctx, w)).To(Equal(11*telem.SecondTS + 1))
					Expect(all(ctx, d1)).To(Equal([]int64{11}))
					Expect(w.Close(ctx)).To(Succeed())
				},
			)

			It(
				"Should commit at once after a write that skips some of the keys of its "+
					"frame",
				func(ctx SpecContext) {
					w := open(ctx, cesium.WriterConfig{}, d1, d2)
					step(ctx, w, d1, d2)
					_, skipped := writeSkip(ctx, w, func(k cesium.ChannelKey) bool {
						return k == d1
					}, d1, d2)
					Expect(skipped).To(BeTrue())
					Expect(mustCommit(ctx, w)).To(Equal(11*telem.SecondTS + 1))
					Expect(all(ctx, d1)).To(Equal([]int64{10}))
					Expect(all(ctx, d2)).To(Equal([]int64{10, 11}))
					Expect(w.Close(ctx)).To(Succeed())
				},
			)

			It("Should hold the commit of a moved key alone after a write that skips "+
				"it", func(ctx SpecContext) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2)
				step(ctx, w, d1, d2)
				fr := pause(ctx, w, 64, keys(d1), d2)
				Expect(clockOf(fr, d1)).ToNot(Equal(clockOf(fr, d2)))
				mustCommit(ctx, w)
				at := int64(next)
				step(ctx, w, d1, d2)
				_, skipped := writeSkip(ctx, w, func(k cesium.ChannelKey) bool {
					return k == d1
				}, d1, d2)
				Expect(skipped).To(BeTrue())
				mustCommit(ctx, w)
				Expect(all(ctx, d1)).ToNot(ContainElement(at))
				Expect(all(ctx, d2)).To(ContainElements(at, at+1))
				mustCommit(ctx, w)
				Expect(all(ctx, d1)).To(ContainElement(at))
				Expect(w.Close(ctx)).To(Succeed())
			})

			It("Should keep the unit of a key that moves to a clock of its own", func(
				ctx SpecContext,
			) {
				w := open(ctx, cesium.WriterConfig{
					Units: map[cesium.ChannelKey]uint16{d1: 7},
				}, d1, d2)
				step(ctx, w, d1, d2)
				fr := pause(ctx, w, 64, keys(d1), d2)
				Expect(clockOf(fr, d1)).ToNot(Equal(clockOf(fr, d2)))
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				for key, unit := range map[cesium.ChannelKey]uint16{d1: 7, d2: 0} {
					Expect(read(ctx, telem.TimeRangeMax, key).Series).To(And(
						Not(BeEmpty()),
						HaveEach(HaveField("Unit", unit)),
					))
				}
			})

			It("Should still fail a frame that lacks a key of a group that is not "+
				"adaptive", func(ctx SpecContext) {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:  chTypes,
					Groups: []cesium.Group{{Keys: keys(d1, d2)}},
					Start:  10 * telem.SecondTS,
				}))
				Expect(w.Write(ctx, frameAt(w.Clocks()[0], 10, d1), nil)).Error().
					To(And(
						MatchError(validate.ErrValidation),
						MatchError(ContainSubstring("frame has no series")),
					))
				Expect(w.Close(ctx)).To(MatchError(validate.ErrValidation))
			})

			It("Should refuse an adaptive group with a time_of", func(ctx SpecContext) {
				Expect(db.OpenWriter(ctx, cesium.WriterConfig{
					Types: chTypes,
					Groups: []cesium.Group{
						{Keys: keys(d1), TimeOf: d2, Adaptive: true},
					},
					Start: 10 * telem.SecondTS,
				})).Error().To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("groups.0.adaptive")),
					MatchError(ContainSubstring("cannot be set with time_of")),
				))
			})
		})

		Describe("The pause count", func() {
			It("Should move a key at its 64th pause and not at its 63rd, and keep its "+
				"pointers through 1,000 more pauses", func(ctx SpecContext) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2)
				declared := w.Clocks()[0]
				step(ctx, w, d1, d2)
				fr := pause(ctx, w, 63, keys(d1), d2)
				Expect(clockOf(fr, d1)).To(Equal(declared))
				Expect(lease.count()).To(Equal(1))
				fr = pause(ctx, w, 1, keys(d1), d2)
				moved := clockOf(fr, d1)
				Expect(moved).To(Equal(firstLeased + 1))
				Expect(clockOf(fr, d2)).To(Equal(declared))
				Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{declared}))
				mustCommit(ctx, w)
				pointers := len(read(ctx, telem.TimeRangeMax, d1).Series)
				for i := range 1000 {
					step(ctx, w, d2)
					fr = step(ctx, w, d1, d2)
					if i%100 == 99 {
						mustCommit(ctx, w)
					}
				}
				Expect(clockOf(fr, d1)).To(Equal(moved))
				Expect(read(ctx, telem.TimeRangeMax, d1).Series).To(HaveLen(pointers))
				Expect(lease.count()).To(Equal(2))
				Expect(w.Close(ctx)).To(Succeed())
				Expect(all(ctx, d1)).To(HaveLen(1 + 64 + 1000))
				Expect(handled.list()).To(BeEmpty())
			}, SpecTimeout(5*time.Minute))

			DescribeTable(
				"Should refuse a late write of a moved key with the clock "+
					"that Clocks returns, and store the next one",
				func(
					ctx SpecContext,
					late func() telem.TimeStamp,
				) {
					other := open(
						ctx,
						cesium.WriterConfig{Start: 1000 * telem.SecondTS},
						d1,
					)
					MustSucceed2(
						other.Write(ctx, frameAt(other.Clocks()[0], 1000, d1), nil),
					)
					mustCommit(ctx, other)
					Expect(other.Close(ctx)).To(Succeed())
					w := open(ctx, cesium.WriterConfig{SkipsLate: true}, d1, d2)
					declared := w.Clocks()[0]
					step(ctx, w, d1, d2)
					fr := pause(ctx, w, 64, keys(d1), d2)
					Expect(clockOf(fr, d1)).ToNot(Equal(declared))
					Expect(
						w.Write(ctx, frameAt(declared, late(), d1), nil),
					).Error().
						To(And(
							MatchError(ContainSubstring("channel <%d>: ", d1)),
							WithTransform(func(err error) cesium.ChannelKey {
								late, _ := errors.AsType[cesium.LateError](err)
								return late.Clock
							}, Equal(declared)),
						))
					at := int64(next)
					step(ctx, w, d1, d2)
					mustCommit(ctx, w)
					Expect(w.Close(ctx)).To(Succeed())
					Expect(all(ctx, d1)).To(ContainElement(at))
				},
				Entry("at its last sample", func() telem.TimeStamp { return next - 1 }),
				Entry(
					"at a stored sample ahead",
					func() telem.TimeStamp { return 1000 },
				),
			)

			DescribeTable(
				"Should count no pause at a frame that writes no sample of "+
					"the group",
				func(
					ctx SpecContext,
					between func(ctx SpecContext, w *cesium.Writer),
				) {
					holder := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types:  chTypes,
						Groups: []cesium.Group{{Keys: keys(d4)}},
						Start:  telem.SecondTS,
					}))
					mustWrite(ctx, holder, frameAt(holder.Clocks()[0], 1, d4))
					mustCommit(ctx, holder)
					w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Types: chTypes,
						Groups: []cesium.Group{
							{Keys: keys(d1, d2, d4), Adaptive: true},
							{Keys: keys(d3), Adaptive: true},
						},
						Start: next * telem.SecondTS,
						// The holder keeps d4, so a frame of it fails and leaves w
						// open.
						Inheriting: true,
					}))
					declared := w.Clocks()[0]
					fr := step(ctx, w, d1, d2)
					for range 100 {
						between(ctx, w)
						mustCommit(ctx, w)
						fr = step(ctx, w, d1, d2)
					}
					Expect(clockOf(fr, d1)).To(Equal(declared))
					Expect(lease.count()).To(Equal(3))
					Expect(w.Close(ctx)).To(Succeed())
					Expect(holder.Close(ctx)).To(Succeed())
				},
				Entry(
					"when it holds no key of the group",
					func(ctx SpecContext, w *cesium.Writer) {
						mustWrite(ctx, w, frameAt(w.Clocks()[1], next, d3))
						next++
					},
				),
				Entry(
					"when it holds only the stamps",
					func(ctx SpecContext, w *cesium.Writer) {
						mustWrite(ctx, w, frameAt(w.Clocks()[0], next))
						next++
					},
				),
				Entry("when it fails", func(ctx SpecContext, w *cesium.Writer) {
					Expect(w.Write(ctx, frameAt(w.Clocks()[0], next, d1, d2, d4), nil)).
						Error().To(Satisfy(func(err error) bool {
						_, ok := errors.AsType[cesium.HeldError](err)
						return ok
					}))
					next++
				}),
			)

			It("Should count a skip of a key as a pause, and move no key at a frame "+
				"that skips it", func(ctx SpecContext) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2)
				declared := w.Clocks()[0]
				step(ctx, w, d1, d2)
				var fr cesium.Frame
				for range 64 {
					_, cut := writeSkip(ctx, w, skipping(d1), d1, d2)
					Expect(cut).To(BeTrue())
					fr = step(ctx, w, d1, d2)
				}
				Expect(clockOf(fr, d1)).To(Equal(declared))
				mustCommit(ctx, w)
				fr, cut := writeSkip(ctx, w, skipping(d1), d1, d2)
				Expect(cut).To(BeTrue())
				Expect(fr.Get(d1).Series).To(BeEmpty())
				Expect(lease.count()).To(Equal(1))
				fr = step(ctx, w, d1, d2)
				Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				Expect(all(ctx, d1)).To(HaveLen(1 + 64 + 1))
			})

			It("Should count no pause of a key whose last sample is in a domain that "+
				"ended", func(ctx SpecContext) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2)
				declared := w.Clocks()[0]
				fr := step(ctx, w, d1, d2)
				for range 70 {
					Expect(w.EndDomain(ctx, nil)).To(BeFalse())
					step(ctx, w, d2)
					mustCommit(ctx, w)
					fr = step(ctx, w, d1, d2)
				}
				Expect(clockOf(fr, d1)).To(Equal(declared))
				Expect(lease.count()).To(Equal(1))
				Expect(w.Close(ctx)).To(Succeed())
			})

			It("Should count at open no pause of a key whose segment holds many "+
				"domains", func(ctx SpecContext) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2)
				declared := w.Clocks()[0]
				step(ctx, w, d1, d2)
				for range 70 {
					Expect(w.EndDomain(ctx, nil)).To(BeFalse())
					step(ctx, w, d1, d2)
				}
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				w = open(ctx, cesium.WriterConfig{}, d1, d2)
				Expect(w.Clocks()).To(HaveExactElements(declared))
				step(ctx, w, d1, d2)
				fr := pause(ctx, w, 63, keys(d1), d2)
				Expect(clockOf(fr, d1)).To(Equal(declared))
				fr = pause(ctx, w, 1, keys(d1), d2)
				Expect(clockOf(fr, d1)).ToNot(Equal(declared))
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				Expect(handled.list()).To(BeEmpty())
			})

			It("Should keep a ready key on its clock until a commit, and move it at "+
				"the first frame after the commit", func(ctx SpecContext) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2)
				declared := w.Clocks()[0]
				step(ctx, w, d1, d2)
				var fr cesium.Frame
				for range 70 {
					step(ctx, w, d2)
					fr = step(ctx, w, d1, d2)
				}
				Expect(clockOf(fr, d1)).To(Equal(declared))
				mustCommit(ctx, w)
				fr = step(ctx, w, d1, d2)
				Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
				Expect(w.Close(ctx)).To(Succeed())
			})

			It("Should count a pause once for a frame that a Write fails to write, "+
				"and keep the writer open", func(ctx SpecContext) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2, d3)
				declared := w.Clocks()[0]
				step(ctx, w, d1, d2, d3)
				// d1 and d3 each pause once a cycle, at frames apart, so their last
				// samples end at other alignments and they move apart.
				cycle := func(moving cesium.ChannelKey) {
					GinkgoHelper()
					step(ctx, w, d2)
					mustCommit(ctx, w)
					step(ctx, w, moving, d2)
				}
				for range 62 {
					cycle(d1)
					cycle(d3)
				}
				cycle(d3)
				step(ctx, w, d2)
				mustCommit(ctx, w)
				// The frame is the 64th pause of d3 and the 63rd of d1. The move of d3
				// fails at the end of the ctx of the Write, which writes nothing.
				fr := frameAt(declared, next, d1, d2, d3)
				wctx, cancel := context.WithCancel(ctx)
				defer cancel()
				lease.mu.Lock()
				lease.during, lease.err = cancel, errors.New("lease refused")
				lease.mu.Unlock()
				Expect(w.Write(wctx, fr, nil)).Error().To(MatchError(context.Canceled))
				lease.mu.Lock()
				lease.err = nil
				lease.mu.Unlock()
				fr, cut := MustSucceed2(
					w.Write(ctx, frameAt(declared, next, d1, d2, d3), nil),
				)
				Expect(cut).To(BeFalse())
				next++
				Expect(clockOf(fr, d1)).To(Equal(declared))
				Expect(clockOf(fr, d2)).To(Equal(declared))
				Expect(clockOf(fr, d3)).ToNot(Equal(declared))
				Expect(handled.list()).To(BeEmpty())
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				Expect(all(ctx, d1)).To(HaveLen(1 + 62 + 1))
			})

			It("Should count the pause of a key that stays at a frame that moves "+
				"another key", func(ctx SpecContext) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2, d3)
				declared := w.Clocks()[0]
				step(ctx, w, d1, d2, d3)
				// d1 and d3 each pause once a cycle, at frames apart, so their last
				// samples end at other alignments and they move apart.
				cycle := func(moving cesium.ChannelKey) cesium.Frame {
					GinkgoHelper()
					step(ctx, w, d2)
					mustCommit(ctx, w)
					return step(ctx, w, moving, d2)
				}
				for range 62 {
					cycle(d1)
					cycle(d3)
				}
				cycle(d3)
				step(ctx, w, d2)
				mustCommit(ctx, w)
				// The frame is the 64th pause of d3 and the 63rd of d1, so only d3
				// moves.
				fr := step(ctx, w, d1, d2, d3)
				Expect(clockOf(fr, d1)).To(Equal(declared))
				Expect(clockOf(fr, d3)).To(Equal(firstLeased + 1))
				fr = cycle(d1)
				Expect(clockOf(fr, d1)).To(Equal(firstLeased + 2))
				Expect(clockOf(fr, d2)).To(Equal(declared))
				Expect(lease.count()).To(Equal(3))
				Expect(handled.list()).To(BeEmpty())
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				Expect(all(ctx, d1)).To(HaveLen(1 + 64))
			})

			It("Should count the pause of a frame whose plan waits for a sync of the "+
				"stamps that a group with a source moves from", func(ctx SpecContext) {
				// d4, the source, has samples at 6 and 7 on idx, at 12 and 13 on a
				// picked clock, and at 10 and 11 on idx that source keeps not durable.
				stamps := func(
					clock cesium.ChannelKey,
					s ...telem.TimeStamp,
				) cesium.Frame {
					v := make([]int64, len(s))
					for i, x := range s {
						v[i] = int64(x)
					}
					return telem.MultiFrame(
						[]cesium.ChannelKey{clock, d4},
						[]telem.Series{
							telem.NewSeriesSecondsTSV(s...),
							telem.NewSeriesV(v...),
						},
					)
				}
				write := func(
					cfg cesium.WriterConfig,
					s ...telem.TimeStamp,
				) *cesium.Writer {
					GinkgoHelper()
					cfg.Types, cfg.Start = chTypes, s[0]*telem.SecondTS
					w := MustSucceed(db.OpenWriter(ctx, cfg))
					MustSucceed2(w.Write(ctx, stamps(w.Clocks()[0], s...), nil))
					mustCommit(ctx, w)
					return w
				}
				onIdx := cesium.WriterConfig{Clock: idx, Channels: keys(idx, d4)}
				Expect(write(onIdx, 6, 7).Close(ctx)).
					To(Succeed())
				picked := write(
					cesium.WriterConfig{Groups: []cesium.Group{{Keys: keys(d4)}}},
					12, 13,
				)
				Expect(picked.Clocks()[0]).ToNot(Equal(idx))
				Expect(picked.Close(ctx)).To(Succeed())
				onIdx.Bounded = true
				source := write(onIdx, 10, 11)
				var syncs atomic.Int32
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types: chTypes,
					Groups: []cesium.Group{
						{Keys: keys(d1, d2), Adaptive: true},
						{
							TimeOf: d4,
							Keys:   keys(d5),
							SyncClock: func(ctx context.Context) error {
								syncs.Add(1)
								return source.SyncClock(ctx, idx)
							},
						},
					},
					Start: next * telem.SecondTS,
				}))
				declared := w.Clocks()[0]
				// stepAt writes the frame of d1 and d2 at next, and of d5 at the second
				// at of the source.
				stepAt := func(at telem.TimeStamp) cesium.Frame {
					GinkgoHelper()
					fr := frameAt(declared, next, d1, d2).
						Append(w.Clocks()[1], telem.NewSeriesSecondsTSV(at)).
						Append(d5, telem.NewSeriesV(int64(next)))
					next++
					return mustWrite(ctx, w, fr)
				}
				stepAt(10)
				stepAt(11)
				pause(ctx, w, 62, keys(d1), d2)
				step(ctx, w, d2)
				mustCommit(ctx, w)
				// The frame is the 63rd pause of d1. Its sample of d5 moves to the
				// picked clock, so the plan waits for source to sync the stamps of d5
				// on idx, and the Write checks the frame again.
				fr := stepAt(12)
				Expect(syncs.Load()).To(BeEquivalentTo(1))
				Expect(clockOf(fr, d1)).To(Equal(declared))
				fr = pause(ctx, w, 1, keys(d1), d2)
				Expect(clockOf(fr, d1)).ToNot(BeElementOf(declared, idx))
				Expect(clockOf(fr, d2)).To(Equal(declared))
				Expect(handled.list()).To(BeEmpty())
				Expect(w.Close(ctx)).To(Succeed())
				Expect(source.Close(ctx)).To(Succeed())
				Expect(all(ctx, d5)).To(Equal([]int64{10, 11, 137}))
			})

			It("Should count only the pauses in the open segment of a key", func(
				ctx SpecContext,
			) {
				shut(ctx)
				// A segment rolls at the first commit after it holds 41 samples.
				start(ctx, cesium.WithFileSizeCap(41*8*telem.Byte))
				w := open(ctx, cesium.WriterConfig{}, d1, d2)
				declared := w.Clocks()[0]
				step(ctx, w, d1, d2)
				pause(ctx, w, 40, keys(d1), d2)
				// The segment of d1 rolls at the commit of this pause, so its sample is
				// the first of the next segment.
				pause(ctx, w, 1, keys(d1), d2)
				fr := pause(ctx, w, 24, keys(d1), d2)
				Expect(clockOf(fr, d1)).To(Equal(declared))
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				Expect(all(ctx, d1)).To(HaveLen(1 + 40 + 1 + 24))
				Expect(handled.list()).To(BeEmpty())
			})
		})

		Describe("The keys that move together", func() {
			It("Should move two keys that pause together to one clock", func(
				ctx SpecContext,
			) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2, d3)
				step(ctx, w, d1, d2, d3)
				fr := pause(ctx, w, 64, keys(d1, d2), d3)
				Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
				Expect(clockOf(fr, d2)).To(Equal(firstLeased + 1))
				Expect(clockOf(fr, d3)).To(Equal(firstLeased))
				Expect(lease.count()).To(Equal(2))
				Expect(w.Close(ctx)).To(Succeed())
			})

			It("Should go on with a moved key in a writer of two groups", func(
				ctx SpecContext,
			) {
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types: chTypes,
					Groups: []cesium.Group{
						{Keys: keys(d1, d2), Adaptive: true},
						{Keys: keys(d3), Adaptive: true},
					},
					Start: next * telem.SecondTS,
				}))
				declared, clock3 := w.Clocks()[0], w.Clocks()[1]
				step(ctx, w, d1, d2)
				moved := clockOf(pause(ctx, w, 64, keys(d1), d2), d1)
				Expect(moved).ToNot(BeElementOf(declared, clock3))
				from := next
				fr := step(ctx, w, d1, d2)
				Expect(clockOf(fr, d1)).To(Equal(moved))
				Expect(clockOf(fr, d2)).To(Equal(declared))
				fr = mustWrite(ctx, w, frameAt(clock3, next, d3))
				Expect(clockOf(fr, d3)).To(Equal(clock3))
				Expect(clockOf(step(ctx, w, d1), d1)).To(Equal(moved))
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				after := (from * telem.SecondTS).Range(telem.TimeStampMax)
				Expect(values(ctx, after, d1)).
					To(Equal([]int64{int64(from), int64(from) + 1}))
				Expect(values(ctx, after, d2)).To(Equal([]int64{int64(from)}))
				Expect(values(ctx, after, d3)).To(Equal([]int64{int64(from) + 1}))
			})

			It("Should move two keys that pause apart to two clocks", func(
				ctx SpecContext,
			) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2, d3)
				step(ctx, w, d1, d2, d3)
				var first, second cesium.Frame
				for range 64 {
					step(ctx, w, d2, d3)
					mustCommit(ctx, w)
					first = step(ctx, w, d1, d3)
					mustCommit(ctx, w)
					second = step(ctx, w, d1, d2, d3)
				}
				Expect(clockOf(first, d1)).To(Equal(firstLeased + 1))
				Expect(clockOf(second, d2)).To(Equal(firstLeased + 2))
				Expect(lease.count()).To(Equal(3))
				Expect(w.Close(ctx)).To(Succeed())
			})

			It("Should move a key at 63 pauses with one at 64 that paused with it",
				func(ctx SpecContext) {
					w := open(ctx, cesium.WriterConfig{}, d1, d2, d3)
					step(ctx, w, d1, d2, d3)
					pause(ctx, w, 1, keys(d1), d2, d3)
					fr := pause(ctx, w, 63, keys(d1, d2), d3)
					Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
					Expect(clockOf(fr, d2)).To(Equal(firstLeased + 1))
					Expect(lease.count()).To(Equal(2))
					Expect(w.Close(ctx)).To(Succeed())
				})

			It("Should move two sets with different last ends at one frame to two "+
				"clocks", func(ctx SpecContext) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2, d3, d4, d5)
				step(ctx, w, d1, d2, d3, d4, d5)
				var fr cesium.Frame
				for range 64 {
					step(ctx, w, d3, d4, d5)
					step(ctx, w, d5)
					mustCommit(ctx, w)
					fr = step(ctx, w, d1, d2, d3, d4, d5)
				}
				Expect(clockOf(fr, d1)).To(Equal(clockOf(fr, d2)))
				Expect(clockOf(fr, d3)).To(Equal(clockOf(fr, d4)))
				Expect([]cesium.ChannelKey{clockOf(fr, d1), clockOf(fr, d3)}).
					To(ConsistOf(firstLeased+1, firstLeased+2))
				Expect(clockOf(fr, d5)).To(Equal(firstLeased))
				Expect(lease.count()).To(Equal(3))
				Expect(w.Close(ctx)).To(Succeed())
			})
		})

		Describe("A move that fails", func() {
			DescribeTable("Should write the frame, keep the key on its clock, report "+
				"the error once, and count again",
				func(
					ctx SpecContext,
					arm func(ctx SpecContext),
					disarm func(),
					cause any,
				) {
					w := open(ctx, cesium.WriterConfig{}, d1, d2)
					declared := w.Clocks()[0]
					step(ctx, w, d1, d2)
					pause(ctx, w, 63, keys(d1), d2)
					step(ctx, w, d2)
					mustCommit(ctx, w)
					arm(ctx)
					fr := step(ctx, w, d1, d2)
					disarm()
					Expect(clockOf(fr, d1)).To(Equal(declared))
					fr = pause(ctx, w, 1, keys(d1), d2)
					Expect(clockOf(fr, d1)).To(Equal(declared))
					Expect(handled.list()).To(HaveExactElements(And(
						MatchError(ContainSubstring("pause move failed")),
						MatchError(cause),
					)))
					mustCommit(ctx, w)
					Expect(w.Close(ctx)).To(Succeed())
					Expect(all(ctx, d2)).To(HaveLen(1 + 63*2 + 2 + 2))
				},
				Entry("of a lease",
					func(SpecContext) { lease.err = errors.New("lease refused") },
					func() {},
					ContainSubstring("lease refused"),
				),
				Entry("of the sync of the directory of the clock",
					func(SpecContext) { refuse.Store(true) },
					func() { refuse.Store(false) },
					errRootRefused,
				),
				Entry("of a live intent on the key",
					func(SpecContext) {
						Expect(db.Delete([]cesium.ChannelKey{d1})).To(Succeed())
					},
					func() {},
					ContainSubstring("delete intent"),
				),
			)
		})

		It("Should keep the bool of Write false after a move, and commit with a skip "+
			"that refuses the clock of the move", func(ctx SpecContext) {
			w := open(ctx, cesium.WriterConfig{}, d1, d2)
			declared := w.Clocks()[0]
			authority := func(k cesium.ChannelKey) bool {
				return k != declared && k != d1 && k != d2
			}
			step(ctx, w, d1, d2)
			pause(ctx, w, 63, keys(d1), d2)
			step(ctx, w, d2)
			mustCommit(ctx, w)
			fr, cut := writeSkip(ctx, w, authority, d1, d2)
			Expect(cut).To(BeFalse())
			Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
			fr, cut = writeSkip(ctx, w, authority, d1, d2)
			Expect(cut).To(BeFalse())
			Expect(fr.Get(d1).Series).To(HaveLen(1))
			_, cut = MustSucceed2(w.Commit(ctx, authority))
			Expect(cut).To(BeFalse())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(all(ctx, d1)).To(HaveLen(1 + 64 + 1))
		})

		It(
			"Should ask skip once for each key in a Write, and again in the next Commit "+
				"and the next Write",
			func(ctx SpecContext) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2)
				declared := w.Clocks()[0]
				step(ctx, w, d1, d2)
				pause(ctx, w, 64, keys(d1), d2)
				mustCommit(ctx, w)
				var asked, held []cesium.ChannelKey
				skip := func(k cesium.ChannelKey) bool {
					asked = append(asked, k)
					return slices.Contains(held, k)
				}
				fr, cut := writeSkip(ctx, w, skip, d1, d2)
				Expect(cut).To(BeFalse())
				Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
				Expect(asked).To(ConsistOf(declared, d1, d2))
				asked, held = nil, keys(d1)
				_, cut = MustSucceed2(w.Commit(ctx, skip))
				Expect(cut).To(BeTrue())
				Expect(asked).To(ContainElements(declared, d1, d2))
				Expect(all(ctx, d1)).To(HaveLen(1 + 64))
				Expect(all(ctx, d2)).To(HaveLen(1 + 64*2 + 1))
				asked, held = nil, keys(d2)
				fr, cut = writeSkip(ctx, w, skip, d1, d2)
				Expect(cut).To(BeTrue())
				Expect(fr.Get(d2).Series).To(BeEmpty())
				Expect(asked).To(ConsistOf(declared, d1, d2))
				held = nil
				fr, cut = writeSkip(ctx, w, skip, d1, d2)
				Expect(cut).To(BeFalse())
				Expect(fr.Get(d2).Series).To(HaveLen(1))
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				Expect(all(ctx, d1)).To(HaveLen(1 + 64 + 3))
				Expect(all(ctx, d2)).To(HaveLen(1 + 64*2 + 2))
			},
		)

		It("Should ask skip again at the commit of a Write that commits", func(
			ctx SpecContext,
		) {
			w := open(ctx, cesium.WriterConfig{EnableAutoCommit: new(true)}, d1, d2)
			declared := w.Clocks()[0]
			var asked []cesium.ChannelKey
			_, cut := writeSkip(ctx, w, func(k cesium.ChannelKey) bool {
				asked = append(asked, k)
				return false
			}, d1, d2)
			Expect(cut).To(BeFalse())
			Expect(asked).To(ConsistOf(declared, d1, d2, declared, d1, d2))
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should not give each record of a commit room for every key", func(
			ctx SpecContext,
		) {
			many := make([]cesium.ChannelKey, 1000)
			for i := range many {
				many[i] = GenerateChannelKey()
				chTypes[many[i]] = telem.Int64T
			}
			w := open(ctx, cesium.WriterConfig{}, many...)
			for _, key := range many {
				step(ctx, w, key)
			}
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			mustCommit(ctx, w)
			runtime.ReadMemStats(&after)
			// A slot takes 16 bytes, and each key is alone in its record.
			room := uint64(len(many) * len(many) * 16)
			Expect(after.TotalAlloc - before.TotalAlloc).
				To(BeNumerically("<", room/2))
			Expect(all(ctx, many[0])).To(Equal([]int64{10}))
			Expect(all(ctx, many[len(many)-1])).To(HaveLen(1))
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should end the domain of the declared clock and of the clock of a move at "+
			"once, by the skip of the declared clock", func(ctx SpecContext) {
			w := open(ctx, cesium.WriterConfig{}, d1, d2)
			declared, moved := w.Clocks()[0], firstLeased+1
			step(ctx, w, d1, d2)
			pause(ctx, w, 64, keys(d1), d2)
			// domains writes a frame, and returns the alignment domain of each clock.
			domains := func() []uint32 {
				GinkgoHelper()
				fr := step(ctx, w, d1, d2)
				return []uint32{
					fr.Get(declared).Series[0].Alignment.DomainIndex(),
					fr.Get(moved).Series[0].Alignment.DomainIndex(),
				}
			}
			first := domains()
			Expect(w.EndDomain(ctx, skipping(declared), declared)).To(BeTrue())
			Expect(domains()).To(Equal(first))
			// A session knows no authority over the clock of the move.
			Expect(w.EndDomain(ctx, skipping(moved), declared)).To(BeFalse())
			ended := domains()
			Expect(ended[0]).ToNot(Equal(first[0]))
			Expect(ended[1]).ToNot(Equal(first[1]))
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(all(ctx, d1)).To(HaveLen(1 + 64 + 3))
		})

		It("Should return the stamps of each clock of a frame, and name the clock of "+
			"each series", func(ctx SpecContext) {
			w := open(ctx, cesium.WriterConfig{}, d1, d2)
			declared, moved := w.Clocks()[0], firstLeased+1
			step(ctx, w, d1, d2)
			pause(ctx, w, 63, keys(d1), d2)
			step(ctx, w, d2)
			mustCommit(ctx, w)
			fr := step(ctx, w, d1, d2)
			Expect(clockOf(fr, d1)).To(Equal(moved))
			Expect(clockOf(fr, d2)).To(Equal(declared))
			Expect(clockOf(fr, declared)).To(Equal(declared))
			Expect(clockOf(fr, moved)).To(Equal(moved))
			Expect(
				fr.Get(moved).Series[0].Data,
			).To(Equal(fr.Get(declared).Series[0].Data))
			fr = step(ctx, w, d1)
			Expect(fr.Get(declared).Series).To(BeEmpty())
			Expect(clockOf(fr, moved)).To(Equal(moved))
			fr = step(ctx, w, d2)
			Expect(fr.Get(moved).Series).To(BeEmpty())
			Expect(clockOf(fr, declared)).To(Equal(declared))
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should leave the keys and series of the caller's frame as they were when "+
			"a Write adds the stamps of a move", func(ctx SpecContext) {
			w := open(ctx, cesium.WriterConfig{}, d1, d2)
			declared, moved := w.Clocks()[0], firstLeased+1
			step(ctx, w, d1, d2)
			pause(ctx, w, 63, keys(d1), d2)
			step(ctx, w, d2)
			mustCommit(ctx, w)
			// write writes a frame of d1 and d2 whose arrays hold one more entry of the
			// caller past the frame, where an append would land.
			write := func() {
				GinkgoHelper()
				keysBuf := []cesium.ChannelKey{declared, d1, d2, d7}
				seriesBuf := []telem.Series{
					telem.NewSeriesSecondsTSV(next),
					telem.NewSeriesV(int64(next)),
					telem.NewSeriesV(int64(next)),
					telem.NewSeriesV[int64](-1),
				}
				keysBefore := slices.Clone(keysBuf)
				seriesBefore := slices.Clone(seriesBuf)
				fr := telem.MultiFrame(keysBuf[:3], seriesBuf[:3])
				out, cut := MustSucceed2(w.Write(ctx, fr, nil))
				next++
				Expect(cut).To(BeFalse())
				Expect(clockOf(out, d1)).To(Equal(moved))
				Expect(clockOf(out, moved)).To(Equal(moved))
				Expect(keysBuf).To(Equal(keysBefore))
				Expect(seriesBuf).To(Equal(seriesBefore))
			}
			write()
			write()
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should read every sample of a moved key once, in order, at its time", func(
			ctx SpecContext,
		) {
			w := open(ctx, cesium.WriterConfig{}, d1, d2)
			step(ctx, w, d1, d2)
			fr := pause(ctx, w, 64, keys(d1), d2)
			Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
			at := next - 1
			step(ctx, w, d1)
			step(ctx, w, d1, d2)
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(values(ctx, telem.NewRangeSeconds(int(at-2), int(at+2)), d1)).
				To(Equal([]int64{int64(at - 2), int64(at), int64(at + 1)}))
			stored := all(ctx, d1)
			Expect(stored).To(HaveLen(1 + 64 + 2))
			Expect(slices.IsSorted(stored)).To(BeTrue())
			Expect(slices.Compact(slices.Clone(stored))).To(Equal(stored))
		})

		It("Should go on with the segment of a moved key on its clock in a second "+
			"session", func(ctx SpecContext) {
			w := open(ctx, cesium.WriterConfig{}, d1, d2, d3)
			declared := w.Clocks()[0]
			step(ctx, w, d1, d2, d3)
			fr := pause(ctx, w, 64, keys(d1), d2, d3)
			moved := clockOf(fr, d1)
			Expect(moved).To(Equal(firstLeased + 1))
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			files, leased := countFiles(fs, channelKeyToPath(d1)), lease.count()
			w = open(ctx, cesium.WriterConfig{}, d1, d2, d3)
			Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{declared}))
			fr = step(ctx, w, d1, d2, d3)
			for i := 0; i < 130 && clockOf(fr, d1) == declared; i++ {
				fr = pause(ctx, w, 1, keys(d1), d2, d3)
			}
			Expect(clockOf(fr, d1)).To(Equal(moved))
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(lease.count()).To(Equal(leased))
			Expect(countFiles(fs, channelKeyToPath(d1))).To(Equal(files))
			stored := all(ctx, d1)
			Expect(slices.IsSorted(stored)).To(BeTrue())
			Expect(stored[len(stored)-1]).To(Equal(int64(next - 1)))
		})

		DescribeTable(
			"Should go on with the stretch of the clock of a key that moves at "+
				"its first write only in a session with a start",
			func(ctx SpecContext, started bool) {
				shut(ctx)
				// A writer with no start opens at the time of the clock.
				start(ctx, cesium.WithClock(timetestutil.NewClock(time.Unix(1000, 0))))
				session := func() *cesium.Writer {
					GinkgoHelper()
					cfg := cesium.WriterConfig{
						Types:  chTypes,
						Groups: []cesium.Group{{Keys: keys(d1, d2), Adaptive: true}},
					}
					if started {
						cfg.Start = next * telem.SecondTS
					}
					return MustSucceed(db.OpenWriter(ctx, cfg))
				}
				alignment := func(at telem.TimeStamp) telem.Alignment {
					GinkgoHelper()
					tr := (at * telem.SecondTS).SpanRange(telem.Second)
					series := read(ctx, tr, d1).Series
					Expect(series).To(HaveLen(1))
					return series[0].Alignment
				}
				w := session()
				step(ctx, w, d1, d2)
				for range 70 {
					step(ctx, w, d2)
					step(ctx, w, d1, d2)
				}
				mustCommit(ctx, w)
				moved := clockOf(step(ctx, w, d1, d2), d1)
				Expect(moved).To(Equal(firstLeased + 1))
				next += 29
				step(ctx, w, d1, d2)
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				last, late := next-1, next+9
				next += 29
				w = session()
				Expect(clockOf(step(ctx, w, d1, d2), d1)).To(Equal(moved))
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				if started {
					Expect(alignment(next - 1)).To(Equal(alignment(last).AddSamples(1)))
					return
				}
				Expect(alignment(next - 1).DomainIndex()).
					ToNot(Equal(alignment(last).DomainIndex()))
				backlog := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:   chTypes,
					Groups:  []cesium.Group{{Keys: keys(d1)}},
					Start:   late * telem.SecondTS,
					Bounded: true,
				}))
				mustWrite(ctx, backlog, frameAt(backlog.Clocks()[0], late, d1))
				mustCommit(ctx, backlog)
				Expect(backlog.Close(ctx)).To(Succeed())
				Expect(all(ctx, d1)).To(ContainElement(int64(late)))
				Expect(handled.list()).To(BeEmpty())
			},
			Entry("and so with a start", true),
			Entry("and not with no start, so a late sample finds its time free", false),
		)

		It("Should let a session that waits for a moved key take it after a close "+
			"right after the move", func(ctx SpecContext) {
			w := open(ctx, cesium.WriterConfig{}, d1, d2)
			step(ctx, w, d1, d2)
			fr := pause(ctx, w, 64, keys(d1), d2)
			Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
			waiting := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:      chTypes,
				Groups:     []cesium.Group{{Keys: keys(d1)}},
				Start:      10 * telem.SecondTS,
				Inheriting: true,
			}))
			clock := waiting.Clocks()[0]
			Expect(waiting.Write(ctx, frameAt(clock, next, d1), nil)).Error().
				To(Satisfy(func(err error) bool {
					_, ok := errors.AsType[cesium.HeldError](err)
					return ok
				}))
			Expect(w.Close(ctx)).To(Succeed())
			mustWrite(ctx, waiting, frameAt(clock, next, d1))
			mustCommit(ctx, waiting)
			Expect(waiting.Close(ctx)).To(Succeed())
			stored := all(ctx, d1)
			Expect(stored).To(HaveLen(1 + 63 + 1))
			Expect(stored[len(stored)-1]).To(Equal(int64(next)))
			Expect(slices.IsSorted(stored)).To(BeTrue())
		})

		It("Should move no key of a group whose keys would all move", func(
			ctx SpecContext,
		) {
			w := open(ctx, cesium.WriterConfig{}, d1, d2)
			declared := w.Clocks()[0]
			step(ctx, w, d1, d2)
			for range 70 {
				step(ctx, w, d1)
				step(ctx, w, d2)
			}
			mustCommit(ctx, w)
			fr := step(ctx, w, d1, d2)
			Expect(clockOf(fr, d1)).To(Equal(declared))
			Expect(clockOf(fr, d2)).To(Equal(declared))
			Expect(lease.count()).To(Equal(1))
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
		})

		It("Should keep the last key of a writer on its clock after a move of the "+
			"others", func(ctx SpecContext) {
			w := open(ctx, cesium.WriterConfig{}, d1, d2)
			declared := w.Clocks()[0]
			step(ctx, w, d1, d2)
			fr := pause(ctx, w, 64, keys(d1), d2)
			Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
			fr = pause(ctx, w, 70, keys(d2), d1)
			Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
			Expect(clockOf(fr, d2)).To(Equal(declared))
			Expect(lease.count()).To(Equal(2))
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(all(ctx, d1)).To(HaveLen(1 + 64 + 2*70))
			Expect(all(ctx, d2)).To(HaveLen(1 + 2*64 + 70))
			Expect(handled.list()).To(BeEmpty())
		})

		It("Should keep the keys of a script that opens again on its clocks, with no "+
			"new lease", func(ctx SpecContext) {
			script := func() {
				GinkgoHelper()
				w := open(ctx, cesium.WriterConfig{}, d1, d2)
				Expect(w.Clocks()).To(HaveLen(1))
				declared := w.Clocks()[0]
				fr := step(ctx, w, d1, d2)
				for i := 0; i < 130 && clockOf(fr, d1) == declared; i++ {
					fr = pause(ctx, w, 1, keys(d1), d2)
				}
				Expect(clockOf(fr, d1)).ToNot(Equal(declared))
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
			}
			script()
			Expect(lease.count()).To(Equal(2))
			for range 2 {
				shut(ctx)
				start(ctx)
				script()
				Expect(lease.count()).To(Equal(2))
			}
		})

		It("Should pick another clock for a move when another writer takes the one "+
			"that it picked", func(ctx SpecContext) {
			wroteKeys := func(ks ...cesium.ChannelKey) cesium.ChannelKey {
				GinkgoHelper()
				w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
					Types:  chTypes,
					Groups: []cesium.Group{{Keys: ks}},
					Start:  next * telem.SecondTS,
				}))
				step(ctx, w, ks...)
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				return w.Clocks()[0]
			}
			Expect(wroteKeys(d2, d5)).To(Equal(firstLeased))
			taken := wroteKeys(d6, d7)
			Expect(taken).To(Equal(firstLeased + 1))
			w := open(ctx, cesium.WriterConfig{}, d2, d3, d5, d6)
			Expect(w.Clocks()).To(Equal([]cesium.ChannelKey{firstLeased}))
			step(ctx, w, d2, d3, d5, d6)
			var (
				fr    cesium.Frame
				taker *cesium.Writer
			)
			for i := range 64 {
				step(ctx, w, d2, d3, d5)
				step(ctx, w, d2, d5)
				mustCommit(ctx, w)
				if i == 63 {
					lease.during = func() {
						taker = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Types:  chTypes,
							Groups: []cesium.Group{{Keys: keys(d7)}},
							Start:  next * telem.SecondTS,
						}))
					}
				}
				fr = step(ctx, w, d2, d3, d5, d6)
			}
			Expect(taker.Clocks()).To(Equal([]cesium.ChannelKey{taken}))
			Expect(clockOf(fr, d3)).To(Equal(firstLeased + 2))
			Expect(clockOf(fr, d6)).To(Equal(firstLeased + 3))
			Expect(lease.count()).To(Equal(4))
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(taker.Close(ctx)).To(Succeed())
			Expect(all(ctx, d6)).To(HaveLen(1 + 1 + 64))
		})

		DescribeTable("Should move no key of a writer",
			func(ctx SpecContext, cfg cesium.WriterConfig) {
				w := open(ctx, cfg, d1, d2)
				declared := w.Clocks()[0]
				step(ctx, w, d1, d2)
				fr := pause(ctx, w, 100, keys(d1), d2)
				Expect(clockOf(fr, d1)).To(Equal(declared))
				Expect(lease.count()).To(Equal(1))
				Expect(w.Close(ctx)).To(Succeed())
			},
			Entry("that is bounded", cesium.WriterConfig{Bounded: true}),
			Entry("that is unstored", cesium.WriterConfig{Unstored: true}),
		)

		Describe("A time range delete of the samples that a moved key left", func() {
			It("Should delete them, and remove the segment once the writer closes",
				func(ctx SpecContext) {
					w := open(ctx, cesium.WriterConfig{}, d1, d2)
					step(ctx, w, d1, d2)
					fr := pause(ctx, w, 64, keys(d1), d2)
					Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
					at := next - 1
					mustCommit(ctx, w)
					Expect(w.Sync(ctx)).To(Succeed())
					files := countFiles(fs, channelKeyToPath(d1))
					Expect(db.DeleteTimeRange(
						ctx,
						[]cesium.ChannelKey{d1},
						nil,
						telem.NewRangeSeconds(10, int(at)),
					)).To(Succeed())
					Expect(all(ctx, d1)).To(Equal([]int64{int64(at)}))
					Expect(w.Close(ctx)).To(Succeed())
					Eventually(func() int {
						return countFiles(fs, channelKeyToPath(d1))
					}).Should(BeNumerically("<", files))
					Expect(all(ctx, d1)).To(Equal([]int64{int64(at)}))
				})

			It("Should leave them before they are durable", func(ctx SpecContext) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2)
				step(ctx, w, d1, d2)
				fr := pause(ctx, w, 64, keys(d1), d2)
				Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
				at := next - 1
				mustCommit(ctx, w)
				Expect(db.DeleteTimeRange(
					ctx,
					[]cesium.ChannelKey{d1},
					nil,
					telem.NewRangeSeconds(10, int(at)),
				)).To(Succeed())
				Expect(w.Close(ctx)).To(Succeed())
				Expect(all(ctx, d1)).To(HaveLen(1 + 64))
			})
		})

		It("Should not stall a sync or a takeover of another session while a move "+
			"leases a clock", func(ctx SpecContext) {
			from := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    chTypes,
				Clock:    idx,
				Channels: keys(idx, d7),
				Start:    telem.SecondTS,
			}))
			mustWrite(ctx, from, telem.MultiFrame(
				keys(idx, d7),
				[]telem.Series{
					telem.NewSeriesSecondsTSV(1),
					telem.NewSeriesV[int64](1),
				},
			))
			mustCommit(ctx, from)
			theirs := GenerateChannelKey()
			theirTypes := maps.Clone(chTypes)
			theirTypes[theirs] = telem.TimestampT
			to := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:      theirTypes,
				Clock:      theirs,
				Channels:   keys(theirs, d7),
				Start:      telem.SecondTS + 1,
				Inheriting: true,
			}))
			w := open(ctx, cesium.WriterConfig{}, d1, d2)
			step(ctx, w, d1, d2)
			pause(ctx, w, 63, keys(d1), d2)
			step(ctx, w, d2)
			mustCommit(ctx, w)
			leased := false
			lease.during = func() {
				Expect(from.SyncClock(ctx, idx)).To(Succeed())
				Expect(db.Takeover(ctx, from, to, d7)).To(Succeed())
				leased = true
			}
			fr := step(ctx, w, d1, d2)
			Expect(leased).To(BeTrue())
			Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
			Expect(w.Close(ctx)).To(Succeed())
			Expect(from.Close(ctx)).To(Succeed())
			Expect(to.Close(ctx)).To(Succeed())
		}, SpecTimeout(time.Minute))

		It("Should let another session sync and take a channel over while keys move, "+
			"and lose no sample of either", func(ctx SpecContext) {
			holder := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:    chTypes,
				Clock:    idx,
				Channels: keys(idx, d7),
				Start:    telem.SecondTS,
			}))
			theirs := GenerateChannelKey()
			theirTypes := maps.Clone(chTypes)
			theirTypes[theirs] = telem.TimestampT
			other := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Types:      theirTypes,
				Clock:      theirs,
				Channels:   keys(theirs, d7),
				Start:      telem.SecondTS,
				Inheriting: true,
			}))
			var (
				done    = make(chan struct{})
				written = make(chan int, 1)
			)
			// The session writes, commits, syncs, and gives its channel to its other
			// writer, on another clock, until the moves end.
			go func() {
				defer GinkgoRecover()
				n := 0
				for {
					select {
					case <-done:
						written <- n
						return
					default:
					}
					n++
					clock := holder.Clocks()[0]
					mustWrite(ctx, holder, telem.MultiFrame(
						keys(clock, d7),
						[]telem.Series{
							telem.NewSeriesSecondsTSV(telem.TimeStamp(n)),
							telem.NewSeriesV(int64(n)),
						},
					))
					mustCommit(ctx, holder)
					Expect(holder.SyncClock(ctx, clock)).To(Succeed())
					Expect(db.Takeover(ctx, holder, other, d7)).To(Succeed())
					holder, other = other, holder
				}
			}()
			for range 24 {
				m1, m2 := GenerateChannelKey(), GenerateChannelKey()
				// Open writers can hold the map, so the loop changes a copy.
				chTypes = maps.Clone(chTypes)
				chTypes[m1], chTypes[m2] = telem.Int64T, telem.Int64T
				w := open(ctx, cesium.WriterConfig{}, m1, m2)
				declared := w.Clocks()[0]
				step(ctx, w, m1, m2)
				pause(ctx, w, 63, keys(m1), m2)
				step(ctx, w, m2)
				mustCommit(ctx, w)
				fr := step(ctx, w, m1, m2)
				Expect(clockOf(fr, m1)).ToNot(Equal(declared))
				mustCommit(ctx, w)
				Expect(w.Close(ctx)).To(Succeed())
				Expect(all(ctx, m1)).To(HaveLen(1 + 64))
			}
			close(done)
			var n int
			Eventually(written).Should(Receive(&n))
			Expect(holder.Close(ctx)).To(Succeed())
			Expect(other.Close(ctx)).To(Succeed())
			Expect(all(ctx, d7)).To(HaveLen(n))
			Expect(handled.list()).To(BeEmpty())
		}, SpecTimeout(5*time.Minute))
	})

	Describe("A crash", func() {
		var disk *fault.FS
		BeforeEach(func() { disk = MustSucceed(fault.New(fault.Config{})) })

		It("Should open with the samples that a sync made durable after a move and "+
			"a log switch", func(ctx SpecContext) {
			fake := timetestutil.NewClock(time.Unix(0, 0))
			fs = disk
			start(ctx, cesium.WithClock(fake))
			create()
			w := open(ctx, cesium.WriterConfig{}, d1, d2)
			step(ctx, w, d1, d2)
			pause(ctx, w, 63, keys(d1), d2)
			step(ctx, w, d2)
			mustCommit(ctx, w)
			Expect(w.Sync(ctx)).To(Succeed())
			synced := all(ctx, d1)
			fr := step(ctx, w, d1, d2)
			Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
			pause(ctx, w, 3, keys(d1), d2)
			mustCommit(ctx, w)
			// Size switches of the log already passed the head names that switchTwice
			// waits for.
			lastHead := func() string {
				GinkgoHelper()
				var last string
				for _, info := range MustSucceed(disk.List("")) {
					if path.Ext(info.Name()) == ".head" && info.Name() > last {
						last = info.Name()
					}
				}
				return last
			}
			awaitSwitchArmed(fake)
			before := lastHead()
			fake.Advance(25 * time.Hour)
			Eventually(
				lastHead,
			).Should(Satisfy(func(h string) bool { return h > before }))
			image := MustSucceed(disk.Crash(fault.CrashConfig{}))
			Expect(w.Close(ctx)).To(Succeed())
			fs = image
			start(ctx)
			stored := all(ctx, d1)
			Expect(len(stored)).To(BeNumerically(">=", len(synced)))
			Expect(stored[:len(synced)]).To(Equal(synced))
			Expect(handled.list()).To(BeEmpty())
			w = open(ctx, cesium.WriterConfig{}, d1, d2)
			step(ctx, w, d1, d2)
			mustCommit(ctx, w)
			Expect(w.Close(ctx)).To(Succeed())
			Expect(all(ctx, d1)[len(all(ctx, d1))-1]).To(Equal(int64(next - 1)))
		})

		It("Should keep after a crash the samples of each clock that a sync covered "+
			"while a key moved", func(ctx SpecContext) {
			fs = disk
			start(ctx)
			create()
			shut(ctx)
			faults := fstestutil.Intercept(disk)
			fs = faults
			start(ctx)
			w := open(ctx, cesium.WriterConfig{}, d1, d2, d3, d4)
			step(ctx, w, d1, d2, d3, d4)
			fr := pause(ctx, w, 64, keys(d1), d2, d3, d4)
			Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
			fr = pause(ctx, w, 64, keys(d2), d3, d4)
			Expect(clockOf(fr, d2)).To(Equal(firstLeased + 2))
			pause(ctx, w, 63, keys(d3), d4)
			step(ctx, w, d4)
			mustCommit(ctx, w)
			covered := make(map[cesium.ChannelKey][]int64, 4)
			for _, key := range keys(d1, d2, d3, d4) {
				covered[key] = all(ctx, key)
			}
			Expect(covered[d1]).To(HaveLen(1 + 64))
			hold := faults.Hold(syncsIn(d4))
			synced := make(chan error, 1)
			go func() { synced <- w.Sync(ctx) }()
			Eventually(hold.Held).Should(BeClosed())
			fr = step(ctx, w, d3, d4)
			Expect(clockOf(fr, d3)).To(Equal(firstLeased + 3))
			hold.Release()
			Eventually(synced).Should(Receive(Succeed()))
			image := MustSucceed(disk.Crash(fault.CrashConfig{}))
			Expect(w.Close(ctx)).To(Succeed())
			fs = image
			start(ctx)
			for key, want := range covered {
				Expect(all(ctx, key)).To(Equal(want))
			}
			Expect(handled.list()).To(BeEmpty())
		}, SpecTimeout(time.Minute))

		It("Should make no sample of a moved key durable before those that it left "+
			"behind", func(ctx SpecContext) {
			calls := fstestutil.Intercept(disk)
			fs = calls
			start(ctx)
			create()
			w := open(ctx, cesium.WriterConfig{}, d1, d2, d3)
			step(ctx, w, d1, d2, d3)
			// d1 moves twice, first with d3, so it leaves samples in two groups.
			fr := pause(ctx, w, 64, keys(d1, d3), d2)
			Expect(clockOf(fr, d1)).To(Equal(firstLeased + 1))
			Expect(clockOf(fr, d3)).To(Equal(firstLeased + 1))
			pause(ctx, w, 63, keys(d1), d2, d3)
			step(ctx, w, d2, d3)
			mustCommit(ctx, w)
			left := all(ctx, d1)
			moved := clockOf(step(ctx, w, d1, d2, d3), d1)
			Expect(moved).To(Equal(firstLeased + 2))
			mustCommit(ctx, w)
			var (
				once  sync.Once
				image *fault.FS
				begun = make(chan struct{})
			)
			// The syncs of the groups that d1 left give that of its last one time to go
			// first.
			for _, key := range keys(d2, d3) {
				calls.Add(
					syncsIn(key),
					func(_ *fstestutil.Call, next func() error) error {
						select {
						case <-begun:
						case <-time.After(200 * time.Millisecond):
						}
						return next()
					},
				)
			}
			calls.Add(
				syncsIn(moved),
				func(_ *fstestutil.Call, next func() error) error {
					defer GinkgoRecover()
					once.Do(func() {
						image = MustSucceed(disk.Crash(fault.CrashConfig{}))
						close(begun)
					})
					return next()
				},
			)
			Expect(w.Sync(ctx)).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(image).ToNot(BeNil())
			fs = image
			start(ctx)
			Expect(all(ctx, d1)).To(Equal(left))
		})

		It("Should lose at open the directory of a move that a crash left before the "+
			"log named a segment in it", func(ctx SpecContext) {
			hook := &atomic.Pointer[func()]{}
			fs = rootSyncHookFS{FS: disk, after: hook}
			start(ctx)
			create()
			w := open(ctx, cesium.WriterConfig{}, d1, d2)
			step(ctx, w, d1, d2)
			pause(ctx, w, 63, keys(d1), d2)
			step(ctx, w, d2)
			mustCommit(ctx, w)
			Expect(w.Sync(ctx)).To(Succeed())
			synced1, synced2 := all(ctx, d1), all(ctx, d2)
			var image *fault.FS
			hook.Store(new(func() {
				image = MustSucceed(disk.Crash(fault.CrashConfig{}))
			}))
			moved := firstLeased + 1
			fr := step(ctx, w, d1, d2)
			Expect(clockOf(fr, d1)).To(Equal(moved))
			Expect(image).ToNot(BeNil())
			Expect(image.Exists(channelKeyToPath(moved))).To(BeTrue())
			Expect(w.Close(ctx)).To(Succeed())
			fs = image
			start(ctx)
			Expect(fs.Exists(channelKeyToPath(moved))).To(BeFalse())
			Expect(all(ctx, d1)).To(Equal(synced1))
			Expect(all(ctx, d2)).To(Equal(synced2))
			Expect(handled.list()).To(BeEmpty())
		})
	})

	Describe("A failed sync of a writer with a move", func() {
		var fail *sync.Map
		BeforeEach(func(ctx SpecContext) {
			fail = &sync.Map{}
			fs = failSyncFS{FS: fs, fail: fail}
			start(ctx)
			create()
		})
		errOld := errors.New("sync of the declared clock failed")
		errNew := errors.New("sync of the clock of the move failed")

		DescribeTable("Should cover the group of each clock and join their errors",
			func(
				ctx SpecContext,
				call func(ctx SpecContext, w *cesium.Writer, declared cesium.ChannelKey) error,
				closed bool,
			) {
				w := open(ctx, cesium.WriterConfig{}, d1, d2)
				declared, moved := w.Clocks()[0], firstLeased+1
				step(ctx, w, d1, d2)
				fr := pause(ctx, w, 64, keys(d1), d2)
				Expect(clockOf(fr, d1)).To(Equal(moved))
				mustCommit(ctx, w)
				Expect(w.Sync(ctx)).To(Succeed())
				synced1, synced2 := all(ctx, d1), all(ctx, d2)
				step(ctx, w, d1, d2)
				mustCommit(ctx, w)
				fail.Store(channelKeyToPath(declared), errOld)
				fail.Store(channelKeyToPath(moved), errNew)
				Expect(
					call(ctx, w, declared),
				).To(And(MatchError(errOld), MatchError(errNew)))
				fail.Clear()
				Expect(all(ctx, d1)).To(Equal(synced1))
				Expect(all(ctx, d2)).To(Equal(synced2))
				if !closed {
					Expect(w.Close(ctx)).To(And(MatchError(errOld), MatchError(errNew)))
				}
			},
			Entry("at Sync", func(
				ctx SpecContext,
				w *cesium.Writer,
				_ cesium.ChannelKey,
			) error {
				return w.Sync(ctx)
			}, false),
			Entry("at SyncClock of the declared clock", func(
				ctx SpecContext,
				w *cesium.Writer,
				declared cesium.ChannelKey,
			) error {
				return w.SyncClock(ctx, declared)
			}, false),
			Entry("at Close", func(
				ctx SpecContext,
				w *cesium.Writer,
				_ cesium.ChannelKey,
			) error {
				return w.Close(ctx)
			}, true),
		)
	})
})
