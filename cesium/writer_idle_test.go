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
	Describe("On the default layout", func() { idleWriterSpecs(false) })
	Describe(
		"On the pointer log",
		func() { idleWriterSpecs(true, cesium.WithPointerLog()) },
	)
})

// idleWriterSpecs declares the specs of a writer with no start on the layout of opts.
func idleWriterSpecs(pointerLog bool, opts ...cesium.Option) {
	// future is later than the open time of every writer, so that a claim from the open
	// time would hold it.
	const future = 8e9 * telem.SecondTS
	var (
		db        *cesium.DB
		idx, data cesium.ChannelKey
		// beforeWrite runs ahead of each write to a file of data.
		beforeWrite func() error
	)
	at := func(seconds telem.TimeStamp) telem.TimeStamp {
		return future + seconds*telem.SecondTS
	}
	open := func(ctx context.Context, cfg cesium.WriterConfig) *cesium.Writer {
		GinkgoHelper()
		if cfg.Channels == nil {
			cfg.Channels = []cesium.ChannelKey{idx, data}
		}
		cfg.Clock = idx
		return MustSucceed(db.OpenWriter(ctx, cfg))
	}
	write := func(
		ctx context.Context,
		w *cesium.Writer,
		value int64,
		stamp telem.TimeStamp,
	) error {
		_, _, err := w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{telem.NewSeriesV(stamp), telem.NewSeriesV(value)},
		), nil)
		return err
	}
	// store writes and commits one sample. The pointer log refuses a conflict at the
	// commit, and the default layout at the write.
	store := func(
		ctx context.Context,
		w *cesium.Writer,
		value int64,
		stamp telem.TimeStamp,
	) error {
		if err := write(ctx, w, value, stamp); err != nil {
			return err
		}
		_, _, err := w.Commit(ctx, nil)
		return err
	}
	// fill stores one sample at stamp through a bounded writer.
	fill := func(ctx context.Context, value int64, stamp telem.TimeStamp) {
		GinkgoHelper()
		w := open(ctx, cesium.WriterConfig{Start: stamp, Bounded: true})
		Expect(write(ctx, w, value, stamp)).To(Succeed())
		Expect(mustCommit(ctx, w)).To(Equal(stamp + 1))
		Expect(w.Close(ctx)).To(Succeed())
	}
	expectStored := func(ctx context.Context, values ...int64) {
		GinkgoHelper()
		stored := make([]int64, 0, len(values))
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
		for _, series := range fr.Get(data).Series {
			stored = append(stored, series.Unmarshal[int64]()...)
		}
		Expect(stored).To(Equal(values))
	}
	keys := func() []cesium.ChannelKey { return []cesium.ChannelKey{idx, data} }

	BeforeEach(func(ctx SpecContext) {
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		beforeWrite = func() error { return nil }
		db = mustOpenDBOnFS(ctx, writeHookFS{
			FS: xfs.NewMem(), dir: strconv.Itoa(int(data)), before: &beforeWrite,
		}, opts...)
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
	})

	It("Should store late data while it has written nothing", func(ctx SpecContext) {
		live := open(ctx, cesium.WriterConfig{})
		Expect(mustCommit(ctx, live)).To(BeZero())
		fill(ctx, 1, at(1))
		fill(ctx, 2, at(2))
		Expect(write(ctx, live, 3, at(10))).To(Succeed())
		Expect(mustCommit(ctx, live)).To(Equal(at(10) + 1))
		fill(ctx, 4, at(5))
		Expect(live.Close(ctx)).To(Succeed())
		expectStored(ctx, 1, 2, 4, 3)
	})

	It("Should let a delete run until its first write", func(ctx SpecContext) {
		fill(ctx, 1, at(1))
		live := open(ctx, cesium.WriterConfig{})
		Expect(db.DeleteTimeRange(ctx, keys(), at(0).Range(at(20)))).To(Succeed())
		Expect(write(ctx, live, 2, at(10))).To(Succeed())
		Expect(db.DeleteTimeRange(ctx, keys(), at(0).Range(at(20)))).
			To(MatchError(ContainSubstring("held by another writer")))
		Expect(mustCommit(ctx, live)).To(Equal(at(10) + 1))
		Expect(live.Close(ctx)).To(Succeed())
		expectStored(ctx, 2)
	})

	It("Should hold the time from its first write, before it commits", func(
		ctx SpecContext,
	) {
		live := open(ctx, cesium.WriterConfig{})
		late := open(ctx, cesium.WriterConfig{Start: at(1), Bounded: true})
		Expect(write(ctx, live, 1, at(10))).To(Succeed())
		Expect(write(ctx, late, 2, at(1))).To(Succeed())
		Expect(write(ctx, late, 3, at(11))).To(Succeed())
		Expect(late.Commit(ctx, nil)).Error().
			To(MatchError(ContainSubstring("held by another writer")))
		Expect(late.Close(ctx)).
			To(MatchError(ContainSubstring("held by another writer")))
		Expect(mustCommit(ctx, live)).To(Equal(at(10) + 1))
		Expect(live.Close(ctx)).To(Succeed())
		expectStored(ctx, 1)
	})

	It("Should fail a first write inside stored data", func(ctx SpecContext) {
		live := open(ctx, cesium.WriterConfig{})
		w := open(ctx, cesium.WriterConfig{Start: at(1), Bounded: true})
		Expect(write(ctx, w, 1, at(1))).To(Succeed())
		Expect(write(ctx, w, 2, at(9))).To(Succeed())
		mustCommit(ctx, w)
		Expect(w.Close(ctx)).To(Succeed())
		conflict := MatchError(ContainSubstring("overlap"))
		Expect(store(ctx, live, 3, at(5))).To(conflict)
		Expect(live.Close(ctx)).To(conflict)
		live = open(ctx, cesium.WriterConfig{})
		Expect(write(ctx, live, 4, at(10))).To(Succeed())
		mustCommit(ctx, live)
		Expect(live.Close(ctx)).To(Succeed())
		expectStored(ctx, 1, 2, 4)
	})

	It("Should open a bounded writer next to a live writer, and refuse its commit "+
		"there", func(ctx SpecContext) {
		live := open(ctx, cesium.WriterConfig{Start: at(10)})
		late := open(ctx, cesium.WriterConfig{Bounded: true})
		Expect(store(ctx, late, 1, at(11))).
			To(MatchError(ContainSubstring("held by another writer")))
		Expect(late.Close(ctx)).
			To(MatchError(ContainSubstring("held by another writer")))
		Expect(write(ctx, live, 2, at(11))).To(Succeed())
		mustCommit(ctx, live)
		Expect(live.Close(ctx)).To(Succeed())
		expectStored(ctx, 2)
	})

	// The pointer log refuses a second live writer of a key at its open.
	if pointerLog {
		It("Should refuse a second live writer of its channels", func(ctx SpecContext) {
			live := open(ctx, cesium.WriterConfig{})
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys(), Clock: idx,
			})).Error().To(MatchError(ContainSubstring("held by another writer")))
			Expect(live.Close(ctx)).To(Succeed())
		})
		return
	}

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
			fill(ctx, 100, at(6))
			fill(ctx, 101, at(20))
			Expect(db.DeleteTimeRange(ctx, keys(), at(20).Range(at(21)))).
				To(Succeed())
			Expect(write(ctx, idle, 102, at(15))).To(Succeed())
			Expect(mustCommit(ctx, idle)).To(Equal(at(15) + 1))
			Expect(idle.Close(ctx)).To(Succeed())
			expectStored(ctx, append(before, 100, 102)...)
		}

		It("Should free the time of a first write that fails on the index", func(
			ctx SpecContext,
		) {
			fill(ctx, 1, at(5))
			idle := open(ctx, cesium.WriterConfig{})
			w := open(ctx, cesium.WriterConfig{})
			Expect(write(ctx, w, 2, at(5))).To(conflict)
			storeAfter(ctx, idle, w, conflict, 1)
		})

		It("Should free the time of a first write that fails on a data channel", func(
			ctx SpecContext,
		) {
			idle := open(ctx, cesium.WriterConfig{})
			w := open(ctx, cesium.WriterConfig{})
			failed := errors.New("write failed")
			beforeWrite = func() error { return failed }
			Expect(write(ctx, w, 1, at(5))).To(MatchError(failed))
			beforeWrite = func() error { return nil }
			storeAfter(ctx, idle, w, MatchError(failed))
		})

		It("Should free the time of samples that it never committed", func(
			ctx SpecContext,
		) {
			idle := open(ctx, cesium.WriterConfig{})
			w := open(ctx, cesium.WriterConfig{})
			Expect(write(ctx, w, 1, at(5))).To(Succeed())
			storeAfter(ctx, idle, w, Succeed())
		})

		It("Should free the time of an open with a start", func(ctx SpecContext) {
			idle := open(ctx, cesium.WriterConfig{})
			storeAfter(ctx, idle, open(ctx, cesium.WriterConfig{Start: at(5)}),
				Succeed())
		})

		It("Should keep the time of a writer that wrote after the failed write", func(
			ctx SpecContext,
		) {
			fill(ctx, 1, at(5))
			other := open(ctx, cesium.WriterConfig{})
			w := open(ctx, cesium.WriterConfig{})
			Expect(write(ctx, w, 2, at(5))).To(conflict)
			Expect(write(ctx, other, 3, at(10))).To(Succeed())
			Expect(w.Close(ctx)).To(conflict)
			Expect(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys(), Clock: idx, Start: at(11), Bounded: true,
			})).Error().To(MatchError(ContainSubstring("held by another writer")))
			Expect(mustCommit(ctx, other)).To(Equal(at(10) + 1))
			Expect(other.Close(ctx)).To(Succeed())
			expectStored(ctx, 1, 3)
		})

		DescribeTable("Should close while another writer waits for the disk", func(
			ctx SpecContext, start telem.TimeStamp, fails, otherFails bool,
		) {
			other := open(ctx, cesium.WriterConfig{})
			idle := open(ctx, cesium.WriterConfig{})
			w := open(ctx, cesium.WriterConfig{Start: start})
			failed := errors.New("write failed")
			closes := Succeed()
			if fails {
				beforeWrite = func() error { return failed }
				Expect(write(ctx, w, 1, at(10))).To(MatchError(failed))
				closes = MatchError(failed)
			}
			held, release := make(chan struct{}), make(chan struct{})
			beforeWrite = func() error {
				close(held)
				<-release
				if otherFails {
					return failed
				}
				return nil
			}
			wrote := make(chan error, 1)
			go func() { wrote <- write(ctx, other, 2, at(11)) }()
			Eventually(held).Should(BeClosed())
			closed := make(chan error, 1)
			go func() { closed <- w.Close(ctx) }()
			Eventually(closed).Should(Receive(closes))
			Consistently(wrote, 10*time.Millisecond).ShouldNot(Receive())
			close(release)
			beforeWrite = func() error { return nil }
			if otherFails {
				Eventually(wrote).Should(Receive(MatchError(failed)))
				Expect(other.Close(ctx)).To(MatchError(failed))
			} else {
				Eventually(wrote).Should(Receive(BeNil()))
				mustCommit(ctx, other)
				Expect(other.Close(ctx)).To(Succeed())
				expectStored(ctx, 2)
			}
			Expect(idle.Close(ctx)).To(Succeed())
		},
			Entry("after no write, with no start", telem.TimeStamp(0), false, false),
			Entry("after no write, with a start", at(5), false, false),
			Entry("after a failed write", telem.TimeStamp(0), true, false),
			Entry("after a failed write, and the other write fails",
				telem.TimeStamp(0), true, true),
		)

		It("Should keep the samples of a writer that shares its domain", func(
			ctx SpecContext,
		) {
			other := open(ctx, cesium.WriterConfig{})
			w := open(ctx, cesium.WriterConfig{})
			Expect(write(ctx, w, 1, at(5))).To(Succeed())
			Expect(write(ctx, other, 2, at(6))).To(Succeed())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(db.DeleteTimeRange(ctx, keys(), at(5).Range(at(9)))).
				To(MatchError(ContainSubstring("held by another writer")))
			Expect(mustCommit(ctx, other)).To(Equal(at(6) + 1))
			Expect(other.Close(ctx)).To(Succeed())
			expectStored(ctx, 1, 2)
		})
	})

	It("Should hold the time of an unstored writer from its first write", func(
		ctx SpecContext,
	) {
		idle := open(ctx, cesium.WriterConfig{})
		live := open(ctx, cesium.WriterConfig{Unstored: true})
		fill(ctx, 1, at(20))
		Expect(write(ctx, live, 2, at(10))).To(Succeed())
		Expect(db.DeleteTimeRange(ctx, keys(), at(0).Range(at(30)))).
			To(MatchError(ContainSubstring("held by another writer")))
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys(), Clock: idx, Start: at(11), Bounded: true,
		})).Error().To(MatchError(ContainSubstring("held by another writer")))
		mustCommit(ctx, live)
		fill(ctx, 3, at(9))
		Expect(live.Close(ctx)).To(Succeed())
		fill(ctx, 4, at(11))
		Expect(idle.Close(ctx)).To(Succeed())
		expectStored(ctx, 3, 4, 1)
	})

	It("Should share its domain with another live writer", func(ctx SpecContext) {
		first := open(ctx, cesium.WriterConfig{})
		second := open(ctx, cesium.WriterConfig{})
		Expect(write(ctx, second, 1, at(1))).To(Succeed())
		mustCommit(ctx, second)
		Expect(write(ctx, first, 2, at(2))).To(Succeed())
		mustCommit(ctx, first)
		Expect(second.Close(ctx)).To(Succeed())
		Expect(write(ctx, first, 3, at(3))).To(Succeed())
		mustCommit(ctx, first)
		Expect(first.Close(ctx)).To(Succeed())
		expectStored(ctx, 1, 2, 3)
	})

	It("Should take the start of a live writer that opens with one", func(
		ctx SpecContext,
	) {
		live := open(ctx, cesium.WriterConfig{})
		started := open(ctx, cesium.WriterConfig{Start: at(5)})
		fill(ctx, 1, at(4))
		Expect(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: keys(), Clock: idx, Start: at(6), Bounded: true,
		})).Error().To(MatchError(ContainSubstring("held by another writer")))
		Expect(started.Close(ctx)).To(Succeed())
		Expect(write(ctx, live, 2, at(7))).To(Succeed())
		mustCommit(ctx, live)
		Expect(live.Close(ctx)).To(Succeed())
		expectStored(ctx, 1, 2)
	})

	It("Should keep the samples of a writer of only a data channel", func(
		ctx SpecContext,
	) {
		w := open(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{idx}, Start: at(1), Bounded: true,
		})
		MustSucceed2(w.Write(
			ctx,
			telem.UnaryFrame(idx, telem.NewSeriesV(at(1), at(2), at(3))),
			nil,
		))
		mustCommit(ctx, w)
		Expect(w.Close(ctx)).To(Succeed())
		live := open(ctx, cesium.WriterConfig{})
		only := open(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{data}, Start: at(1),
		})
		MustSucceed2(only.Write(
			ctx, telem.UnaryFrame(data, telem.NewSeriesV[int64](1, 2)), nil,
		))
		Expect(db.DeleteTimeRange(
			ctx, []cesium.ChannelKey{data}, at(1).Range(at(3)),
		)).To(matchHeld(data, at(1).Range(at(3))))
		Expect(mustCommit(ctx, only)).To(Equal(at(2) + 1))
		Expect(only.Close(ctx)).To(Succeed())
		Expect(live.Close(ctx)).To(Succeed())
		expectStored(ctx, 1, 2)
	})
}
