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
	"strconv"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// writeHookFS calls *before ahead of each write to a file under the directory dir, and
// fails the write with its error.
type writeHookFS struct {
	xfs.FS
	dir    string
	under  bool
	before *func() error
}

type writeHookFile struct {
	xfs.File
	before *func() error
}

func (f writeHookFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	f.FS, f.under = sub, f.under || name == f.dir
	return f, err
}

func (f writeHookFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !f.under {
		return file, err
	}
	return writeHookFile{File: file, before: f.before}, nil
}

func (f writeHookFile) Write(p []byte) (int, error) {
	if err := (*f.before)(); err != nil {
		return 0, err
	}
	return f.File.Write(p)
}

var _ = Describe("Writer with no start", func() {
	Describe("On the default layout", func() {
		f := newIdleFixture()
		firstWriteSpecs(f)
		freedTimeSpecs(f)
		sharedClaimSpecs(f)
	})
	Describe("On the pointer log", func() {
		f := newIdleFixture(cesium.WithPointerLog())
		firstWriteSpecs(f)
		soleWriterSpecs(f)
	})
})

// idleFixture is a DB with an index and a data channel on it for each spec.
type idleFixture struct {
	db        *cesium.DB
	idx, data cesium.ChannelKey
	// beforeWrite runs ahead of each write to a file of data.
	beforeWrite func() error
	// gate holds the syncs of the pointer log once a spec arms it.
	gate *logGate
}

func newIdleFixture(opts ...cesium.Option) *idleFixture {
	f := &idleFixture{}
	BeforeEach(func(ctx SpecContext) {
		f.idx, f.data = GenerateChannelKey(), GenerateChannelKey()
		f.beforeWrite = func() error { return nil }
		f.gate = &logGate{release: make(chan struct{})}
		f.db = mustOpenDBOnFS(ctx, writeHookFS{
			FS:     logGateFS{FS: xfs.NewMem(), gate: f.gate},
			dir:    strconv.Itoa(int(f.data)),
			before: &f.beforeWrite,
		}, opts...)
		createWithIndex(ctx, f.db, f.idx, f.data, telem.Int64T)
	})
	return f
}

// at returns a stamp that is later than the open time of every writer, so that a claim
// from the open time would hold it.
func (*idleFixture) at(seconds telem.TimeStamp) telem.TimeStamp {
	return (8e9 + seconds) * telem.SecondTS
}

func (f *idleFixture) keys() []cesium.ChannelKey {
	return []cesium.ChannelKey{f.idx, f.data}
}

func (f *idleFixture) open(
	ctx context.Context,
	cfg cesium.WriterConfig,
) *cesium.Writer {
	GinkgoHelper()
	if cfg.Channels == nil {
		cfg.Channels = f.keys()
	}
	cfg.Clock = f.idx
	return MustSucceed(f.db.OpenWriter(ctx, cfg))
}

func (f *idleFixture) write(
	ctx context.Context,
	w *cesium.Writer,
	value int64,
	stamp telem.TimeStamp,
) error {
	_, _, err := w.Write(ctx, telem.MultiFrame(
		f.keys(),
		[]telem.Series{telem.NewSeriesV(stamp), telem.NewSeriesV(value)},
	), nil)
	return err
}

// store writes and commits one sample. The pointer log refuses a conflict at the
// commit, and the default layout at the write.
func (f *idleFixture) store(
	ctx context.Context,
	w *cesium.Writer,
	value int64,
	stamp telem.TimeStamp,
) error {
	if err := f.write(ctx, w, value, stamp); err != nil {
		return err
	}
	_, _, err := w.Commit(ctx, nil)
	return err
}

// fill stores one sample at stamp through a bounded writer.
func (f *idleFixture) fill(ctx context.Context, value int64, stamp telem.TimeStamp) {
	GinkgoHelper()
	w := f.open(ctx, cesium.WriterConfig{Start: stamp, Bounded: true})
	Expect(f.write(ctx, w, value, stamp)).To(Succeed())
	Expect(mustCommit(ctx, w)).To(Equal(stamp + 1))
	Expect(w.Close(ctx)).To(Succeed())
}

func (f *idleFixture) expectStored(ctx context.Context, values ...int64) {
	GinkgoHelper()
	stored := make([]int64, 0, len(values))
	fr := MustSucceed(f.db.Read(ctx, telem.TimeRangeMax, f.data))
	for _, series := range fr.Get(f.data).Series {
		stored = append(stored, series.Unmarshal[int64]()...)
	}
	Expect(stored).To(Equal(values))
}

// firstWriteSpecs declares the specs that hold on each layout.
func firstWriteSpecs(f *idleFixture) {
	It("Should store late data while it has written nothing", func(ctx SpecContext) {
		live := f.open(ctx, cesium.WriterConfig{})
		Expect(mustCommit(ctx, live)).To(BeZero())
		f.fill(ctx, 1, f.at(1))
		f.fill(ctx, 2, f.at(2))
		Expect(f.write(ctx, live, 3, f.at(10))).To(Succeed())
		Expect(mustCommit(ctx, live)).To(Equal(f.at(10) + 1))
		f.fill(ctx, 4, f.at(5))
		Expect(live.Close(ctx)).To(Succeed())
		f.expectStored(ctx, 1, 2, 4, 3)
	})

	It("Should let a delete run until its first write", func(ctx SpecContext) {
		f.fill(ctx, 1, f.at(1))
		live := f.open(ctx, cesium.WriterConfig{})
		Expect(f.db.DeleteTimeRange(ctx, f.keys(), f.at(0).Range(f.at(20)))).
			To(Succeed())
		Expect(f.write(ctx, live, 2, f.at(10))).To(Succeed())
		Expect(f.db.DeleteTimeRange(ctx, f.keys(), f.at(0).Range(f.at(20)))).
			To(MatchError(ContainSubstring("held by another writer")))
		Expect(mustCommit(ctx, live)).To(Equal(f.at(10) + 1))
		Expect(live.Close(ctx)).To(Succeed())
		f.expectStored(ctx, 2)
	})

	It("Should hold the time from its first write, before it commits", func(
		ctx SpecContext,
	) {
		live := f.open(ctx, cesium.WriterConfig{})
		late := f.open(ctx, cesium.WriterConfig{Start: f.at(1), Bounded: true})
		Expect(f.write(ctx, live, 1, f.at(10))).To(Succeed())
		Expect(f.write(ctx, late, 2, f.at(1))).To(Succeed())
		Expect(f.write(ctx, late, 3, f.at(11))).To(Succeed())
		Expect(late.Commit(ctx, nil)).Error().
			To(MatchError(ContainSubstring("held by another writer")))
		Expect(late.Close(ctx)).
			To(MatchError(ContainSubstring("held by another writer")))
		Expect(mustCommit(ctx, live)).To(Equal(f.at(10) + 1))
		Expect(live.Close(ctx)).To(Succeed())
		f.expectStored(ctx, 1)
	})

	It("Should fail a first write inside stored data", func(ctx SpecContext) {
		live := f.open(ctx, cesium.WriterConfig{})
		w := f.open(ctx, cesium.WriterConfig{Start: f.at(1), Bounded: true})
		Expect(f.write(ctx, w, 1, f.at(1))).To(Succeed())
		Expect(f.write(ctx, w, 2, f.at(9))).To(Succeed())
		mustCommit(ctx, w)
		Expect(w.Close(ctx)).To(Succeed())
		conflict := MatchError(ContainSubstring("overlap"))
		Expect(f.store(ctx, live, 3, f.at(5))).To(conflict)
		Expect(live.Close(ctx)).To(conflict)
		live = f.open(ctx, cesium.WriterConfig{})
		Expect(f.write(ctx, live, 4, f.at(10))).To(Succeed())
		mustCommit(ctx, live)
		Expect(live.Close(ctx)).To(Succeed())
		f.expectStored(ctx, 1, 2, 4)
	})

	It("Should open a bounded writer next to a live writer, and refuse its commit "+
		"there", func(ctx SpecContext) {
		live := f.open(ctx, cesium.WriterConfig{Start: f.at(10)})
		late := f.open(ctx, cesium.WriterConfig{Bounded: true})
		Expect(f.store(ctx, late, 1, f.at(11))).
			To(MatchError(ContainSubstring("held by another writer")))
		Expect(late.Close(ctx)).
			To(MatchError(ContainSubstring("held by another writer")))
		Expect(f.write(ctx, live, 2, f.at(11))).To(Succeed())
		mustCommit(ctx, live)
		Expect(live.Close(ctx)).To(Succeed())
		f.expectStored(ctx, 2)
	})
}

// soleWriterSpecs declares the specs of the pointer log, where a key has one live
// writer.
func soleWriterSpecs(f *idleFixture) {
	It("Should fail, and hold no time, when ctx ends while its first write waits for "+
		"a delete", func(ctx SpecContext) {
		f.fill(ctx, 1, f.at(1))
		live := f.open(ctx, cesium.WriterConfig{})
		release := sync.OnceFunc(func() { close(f.gate.release) })
		DeferCleanup(release)
		f.gate.after(0)
		deleted := make(chan error, 1)
		go func() {
			deleted <- f.db.DeleteTimeRange(ctx, f.keys(), f.at(0).Range(f.at(20)))
		}()
		Eventually(f.gate.reached.Load).Should(BeNumerically(">", 0))
		writeCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		wrote := make(chan error, 1)
		go func() { wrote <- f.write(writeCtx, live, 2, f.at(10)) }()
		Consistently(wrote, 50*time.Millisecond).ShouldNot(Receive())
		cancel()
		Eventually(wrote).Should(Receive(MatchError(context.Canceled)))
		release()
		Eventually(deleted).Should(Receive(BeNil()))
		f.fill(ctx, 3, f.at(11))
		f.fill(ctx, 4, f.at(9))
		Expect(f.write(ctx, live, 5, f.at(12))).To(MatchError(context.Canceled))
		Expect(live.Close(ctx)).To(MatchError(context.Canceled))
		f.expectStored(ctx, 4, 3)
	})

	It("Should refuse a second live writer of its channels", func(ctx SpecContext) {
		live := f.open(ctx, cesium.WriterConfig{})
		Expect(f.db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: f.keys(), Clock: f.idx,
		})).Error().To(MatchError(ContainSubstring("held by another writer")))
		Expect(live.Close(ctx)).To(Succeed())
	})
}

// freedTimeSpecs declares the specs of the time that a closed writer gives back, next
// to another live writer.
func freedTimeSpecs(f *idleFixture) {
	Describe("Next to a writer that stores nothing", func() {
		conflict := MatchError(ContainSubstring(
			"cannot start writer because there is already data",
		))
		// storeAfter closes w, and expects late data from second 5 on to store next to
		// an idle writer, which then stores its own first sample.
		storeAfter := func(
			ctx context.Context,
			idle, w *cesium.Writer,
			closed OmegaMatcher,
			before ...int64,
		) {
			GinkgoHelper()
			Expect(w.Close(ctx)).To(closed)
			f.fill(ctx, 100, f.at(6))
			f.fill(ctx, 101, f.at(20))
			Expect(f.db.DeleteTimeRange(ctx, f.keys(), f.at(20).Range(f.at(21)))).
				To(Succeed())
			Expect(f.write(ctx, idle, 102, f.at(15))).To(Succeed())
			Expect(mustCommit(ctx, idle)).To(Equal(f.at(15) + 1))
			Expect(idle.Close(ctx)).To(Succeed())
			f.expectStored(ctx, append(before, 100, 102)...)
		}

		It("Should free the time of a first write that fails on the index", func(
			ctx SpecContext,
		) {
			f.fill(ctx, 1, f.at(5))
			idle := f.open(ctx, cesium.WriterConfig{})
			w := f.open(ctx, cesium.WriterConfig{})
			Expect(f.write(ctx, w, 2, f.at(5))).To(conflict)
			storeAfter(ctx, idle, w, conflict, 1)
		})

		It("Should free the time of a first write that fails on a data channel", func(
			ctx SpecContext,
		) {
			idle := f.open(ctx, cesium.WriterConfig{})
			w := f.open(ctx, cesium.WriterConfig{})
			failed := errors.New("write failed")
			f.beforeWrite = func() error { return failed }
			Expect(f.write(ctx, w, 1, f.at(5))).To(MatchError(failed))
			f.beforeWrite = func() error { return nil }
			storeAfter(ctx, idle, w, MatchError(failed))
		})

		It("Should free the time of samples that it never committed", func(
			ctx SpecContext,
		) {
			idle := f.open(ctx, cesium.WriterConfig{})
			w := f.open(ctx, cesium.WriterConfig{})
			Expect(f.write(ctx, w, 1, f.at(5))).To(Succeed())
			storeAfter(ctx, idle, w, Succeed())
		})

		It("Should free the time of an open with a start", func(ctx SpecContext) {
			idle := f.open(ctx, cesium.WriterConfig{})
			storeAfter(ctx, idle, f.open(ctx, cesium.WriterConfig{Start: f.at(5)}),
				Succeed())
		})

		It("Should keep the time of a writer that wrote after the failed write", func(
			ctx SpecContext,
		) {
			f.fill(ctx, 1, f.at(5))
			other := f.open(ctx, cesium.WriterConfig{})
			w := f.open(ctx, cesium.WriterConfig{})
			Expect(f.write(ctx, w, 2, f.at(5))).To(conflict)
			Expect(f.write(ctx, other, 3, f.at(10))).To(Succeed())
			Expect(w.Close(ctx)).To(conflict)
			Expect(f.db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: f.keys(), Clock: f.idx, Start: f.at(11), Bounded: true,
			})).Error().To(MatchError(ContainSubstring("held by another writer")))
			Expect(mustCommit(ctx, other)).To(Equal(f.at(10) + 1))
			Expect(other.Close(ctx)).To(Succeed())
			f.expectStored(ctx, 1, 3)
		})

		DescribeTable("Should close while another writer waits for the disk", func(
			ctx SpecContext, start telem.TimeStamp, fails, otherFails bool,
		) {
			other := f.open(ctx, cesium.WriterConfig{})
			idle := f.open(ctx, cesium.WriterConfig{})
			w := f.open(ctx, cesium.WriterConfig{Start: start})
			failed := errors.New("write failed")
			closes := Succeed()
			if fails {
				f.beforeWrite = func() error { return failed }
				Expect(f.write(ctx, w, 1, f.at(10))).To(MatchError(failed))
				closes = MatchError(failed)
			}
			held, release := make(chan struct{}), make(chan struct{})
			f.beforeWrite = func() error {
				close(held)
				<-release
				if otherFails {
					return failed
				}
				return nil
			}
			wrote := make(chan error, 1)
			go func() { wrote <- f.write(ctx, other, 2, f.at(11)) }()
			Eventually(held).Should(BeClosed())
			closed := make(chan error, 1)
			go func() { closed <- w.Close(ctx) }()
			Eventually(closed).Should(Receive(closes))
			Consistently(wrote, 10*time.Millisecond).ShouldNot(Receive())
			close(release)
			f.beforeWrite = func() error { return nil }
			if otherFails {
				Eventually(wrote).Should(Receive(MatchError(failed)))
				Expect(other.Close(ctx)).To(MatchError(failed))
			} else {
				Eventually(wrote).Should(Receive(BeNil()))
				mustCommit(ctx, other)
				Expect(other.Close(ctx)).To(Succeed())
				f.expectStored(ctx, 2)
			}
			Expect(idle.Close(ctx)).To(Succeed())
		},
			Entry("after no write, with no start", telem.TimeStamp(0), false, false),
			Entry("after no write, with a start", f.at(5), false, false),
			Entry("after a failed write", telem.TimeStamp(0), true, false),
			Entry("after a failed write, and the other write fails",
				telem.TimeStamp(0), true, true),
		)

		It("Should keep the samples of a writer that shares its domain", func(
			ctx SpecContext,
		) {
			other := f.open(ctx, cesium.WriterConfig{})
			w := f.open(ctx, cesium.WriterConfig{})
			Expect(f.write(ctx, w, 1, f.at(5))).To(Succeed())
			Expect(f.write(ctx, other, 2, f.at(6))).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(f.db.DeleteTimeRange(ctx, f.keys(), f.at(5).Range(f.at(9)))).
				To(MatchError(ContainSubstring("held by another writer")))
			Expect(mustCommit(ctx, other)).To(Equal(f.at(6) + 1))
			Expect(other.Close(ctx)).To(Succeed())
			f.expectStored(ctx, 1, 2)
		})
	})
}

// sharedClaimSpecs declares the specs of live writers that share one claim.
func sharedClaimSpecs(f *idleFixture) {
	It("Should hold the time of an unstored writer from its first write", func(
		ctx SpecContext,
	) {
		idle := f.open(ctx, cesium.WriterConfig{})
		live := f.open(ctx, cesium.WriterConfig{Unstored: true})
		f.fill(ctx, 1, f.at(20))
		Expect(f.write(ctx, live, 2, f.at(10))).To(Succeed())
		Expect(f.db.DeleteTimeRange(ctx, f.keys(), f.at(0).Range(f.at(30)))).
			To(MatchError(ContainSubstring("held by another writer")))
		Expect(f.db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: f.keys(), Clock: f.idx, Start: f.at(11), Bounded: true,
		})).Error().To(MatchError(ContainSubstring("held by another writer")))
		mustCommit(ctx, live)
		f.fill(ctx, 3, f.at(9))
		Expect(live.Close(ctx)).To(Succeed())
		f.fill(ctx, 4, f.at(11))
		Expect(idle.Close(ctx)).To(Succeed())
		f.expectStored(ctx, 3, 4, 1)
	})

	It("Should share its domain with another live writer", func(ctx SpecContext) {
		first := f.open(ctx, cesium.WriterConfig{})
		second := f.open(ctx, cesium.WriterConfig{})
		Expect(f.write(ctx, second, 1, f.at(1))).To(Succeed())
		mustCommit(ctx, second)
		Expect(f.write(ctx, first, 2, f.at(2))).To(Succeed())
		mustCommit(ctx, first)
		Expect(second.Close(ctx)).To(Succeed())
		Expect(f.write(ctx, first, 3, f.at(3))).To(Succeed())
		mustCommit(ctx, first)
		Expect(first.Close(ctx)).To(Succeed())
		f.expectStored(ctx, 1, 2, 3)
	})

	It("Should take the start of a live writer that opens with one", func(
		ctx SpecContext,
	) {
		live := f.open(ctx, cesium.WriterConfig{})
		started := f.open(ctx, cesium.WriterConfig{Start: f.at(5)})
		f.fill(ctx, 1, f.at(4))
		Expect(f.db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: f.keys(), Clock: f.idx, Start: f.at(6), Bounded: true,
		})).Error().To(MatchError(ContainSubstring("held by another writer")))
		Expect(started.Close(ctx)).To(Succeed())
		Expect(f.write(ctx, live, 2, f.at(7))).To(Succeed())
		mustCommit(ctx, live)
		Expect(live.Close(ctx)).To(Succeed())
		f.expectStored(ctx, 1, 2)
	})

	It("Should keep the samples of a writer of only a data channel", func(
		ctx SpecContext,
	) {
		w := f.open(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{f.idx}, Start: f.at(1), Bounded: true,
		})
		MustSucceed2(w.Write(
			ctx,
			telem.UnaryFrame(f.idx, telem.NewSeriesV(f.at(1), f.at(2), f.at(3))),
			nil,
		))
		mustCommit(ctx, w)
		Expect(w.Close(ctx)).To(Succeed())
		live := f.open(ctx, cesium.WriterConfig{})
		only := f.open(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{f.data}, Start: f.at(1),
		})
		MustSucceed2(only.Write(
			ctx, telem.UnaryFrame(f.data, telem.NewSeriesV[int64](1, 2)), nil,
		))
		Expect(f.db.DeleteTimeRange(
			ctx, []cesium.ChannelKey{f.data}, f.at(1).Range(f.at(3)),
		)).To(matchHeld(f.data, f.at(1).Range(f.at(3))))
		Expect(mustCommit(ctx, only)).To(Equal(f.at(2) + 1))
		Expect(only.Close(ctx)).To(Succeed())
		Expect(live.Close(ctx)).To(Succeed())
		f.expectStored(ctx, 1, 2)
	})
}
