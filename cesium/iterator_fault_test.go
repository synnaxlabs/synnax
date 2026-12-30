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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Faults of an iterator", func() {
	const (
		index cesium.ChannelKey = 961
		data  cesium.ChannelKey = 962
		ten                     = 10 * telem.Second
	)
	var (
		faulty *FaultyFS
		rec    *Recorder
	)
	// open stores 10 to 14 s on a disk whose reads fail after a call of fail, and opens
	// an iterator on keys.
	open := func(
		ctx context.Context,
		disk string,
		size int64,
		keys ...cesium.ChannelKey,
	) *cesium.Iterator {
		GinkgoHelper()
		faulty = WrapFaultyFS(FileSystems[disk]())
		rec = NewRecorder(faulty)
		db := mustOpenDBOnFS(ctx, rec, cesium.WithChunkSize(size))
		store(ctx, db, index, 10, 14, data)
		return MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds: telem.TimeRangeMax, Channels: keys,
		}))
	}
	fail := func() { faulty.SetOptions(WithFailReadAt()) }
	heal := func() { faulty.SetOptions() }

	// A call is a seek and the read after it.
	type call struct {
		seek func(*cesium.Iterator, context.Context) bool
		read func(context.Context, *cesium.Iterator) bool
	}
	emitNothing := func(cesium.Frame) error {
		return errors.New("the read sent a chunk")
	}
	next := call{(*cesium.Iterator).SeekFirst, func(
		ctx context.Context, i *cesium.Iterator,
	) bool {
		return i.Next(ctx, cesium.AutoSpan)
	}}
	// The read takes one second, so a second read has samples left.
	nextChunks := call{(*cesium.Iterator).SeekFirst, func(
		ctx context.Context, i *cesium.Iterator,
	) bool {
		GinkgoHelper()
		return MustSucceed(i.NextChunks(ctx, telem.Second, emitNothing))
	}}
	// The read starts before the first sample. A start between two samples needs a
	// lookup of the index, whose error PrevChunks returns.
	prevChunks := call{(*cesium.Iterator).SeekLast, func(
		ctx context.Context, i *cesium.Iterator,
	) bool {
		GinkgoHelper()
		return MustSucceed(i.PrevChunks(ctx, ten, emitNothing))
	}}

	DescribeTable("Should keep the error of a failed read until a seek or Close",
		func(ctx SpecContext, disk string, c call, seeks bool) {
			i := open(ctx, disk, 100, index, data)
			Expect(c.seek(i, ctx)).To(BeTrue())
			fail()
			Expect(c.read(ctx, i)).To(BeFalse())
			Expect(i.Error()).To(MatchError(ErrFault))
			rec.Reset()
			Expect(c.read(ctx, i)).To(BeFalse())
			Expect(rec.Count(MatchOp(OpReadAt))).To(BeZero())
			heal()
			if seeks {
				Expect(c.seek(i, ctx)).To(BeTrue())
				Expect(i.Next(ctx, ten)).To(BeTrue())
				Expect(i.Error()).To(Succeed())
			} else {
				Expect(i.Close()).To(MatchError(ErrFault))
			}
			Expect(i.Close()).To(Succeed())
		},
		Entry("Next, then a seek, on disk", "osFS", next, true),
		Entry("Next, then Close", "memFS", next, false),
		Entry("NextChunks, then a seek", "memFS", nextChunks, true),
		Entry("NextChunks, then Close", "memFS", nextChunks, false),
		Entry("PrevChunks, then Close", "memFS", prevChunks, false),
	)

	DescribeTable("Should return the error of a seek whose index lookup fails",
		func(ctx SpecContext, seek func(*cesium.Iterator, context.Context) bool) {
			i := open(ctx, "memFS", 100, data)
			// The ends lie between two samples, so a seek looks them up.
			i.SetBounds(
				(11500 * telem.MillisecondTS).Range(12500 * telem.MillisecondTS),
			)
			fail()
			Expect(seek(i, ctx)).To(BeFalse())
			Expect(i.Error()).To(MatchError(ErrFault))
			heal()
			Expect(seek(i, ctx)).To(BeTrue())
			Expect(i.Close()).To(Succeed())
		},
		Entry("SeekFirst", (*cesium.Iterator).SeekFirst),
		Entry("SeekLast", (*cesium.Iterator).SeekLast),
	)

	DescribeTable("Should fail a chunked read whose index lookup fails after its "+
		"first chunk with an error of the channel that looked it up",
		func(ctx SpecContext, keys ...cesium.ChannelKey) {
			i := open(ctx, "memFS", 4, keys...)
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			emitted := 0
			emit := func(cesium.Frame) error {
				emitted++
				fail()
				return nil
			}
			ok, err := i.NextChunks(ctx, ten, emit)
			Expect(ok).To(BeFalse())
			Expect(err).To(MatchError(ErrFault))
			Expect(MustBeOK(errors.AsType[cesium.ChannelError](err)).Key).To(
				Equal(keys[0]),
			)
			heal()
			Expect(i.NextChunks(ctx, ten, emit)).Error().To(MatchError(ErrFault))
			Expect(i.Next(ctx, ten)).To(BeFalse())
			Expect(i.Error()).To(MatchError(ErrFault))
			// The full text shows that Close gives the error once.
			Expect(i.Close()).To(MatchError(err.Error()))
			Expect(i.NextChunks(ctx, ten, emit)).Error().To(
				MatchError(cesium.ErrIteratorClosed),
			)
			Expect(emitted).To(Equal(1))
		},
		Entry("an index and its data channel", index, data),
		Entry("a data channel alone", data),
	)

	DescribeTable("Should clear the error of a failed chunked read",
		func(ctx SpecContext, reset func(context.Context, *cesium.Iterator)) {
			i := open(ctx, "memFS", 4, index, data)
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			Expect(i.NextChunks(ctx, ten, func(cesium.Frame) error {
				fail()
				return nil
			})).Error().To(MatchError(ErrFault))
			heal()
			Expect(i.Error()).To(MatchError(ErrFault))
			reset(ctx, i)
			Expect(i.Error()).To(Succeed())
			Expect(i.Close()).To(Succeed())
		},
		Entry("on a seek", func(ctx context.Context, i *cesium.Iterator) {
			GinkgoHelper()
			Expect(i.SeekFirst(ctx)).To(BeTrue())
		}),
		Entry("on SetBounds", func(_ context.Context, i *cesium.Iterator) {
			i.SetBounds(telem.TimeRangeMax)
		}),
	)

	DescribeTable("Should end a chunked read whose caller closes the iterator",
		func(ctx SpecContext, disk string, size int64, moved bool, want error) {
			i := open(ctx, disk, size, index)
			Expect(i.SeekFirst(ctx)).To(BeTrue())
			emitted := 0
			ok, err := i.NextChunks(ctx, ten, func(cesium.Frame) error {
				emitted++
				return i.Close()
			})
			Expect(ok).To(Equal(moved))
			if want == nil {
				Expect(err).ToNot(HaveOccurred())
			} else {
				Expect(err).To(MatchError(want))
			}
			Expect(emitted).To(Equal(1))
			Expect(i.Error()).To(MatchError(cesium.ErrIteratorClosed))
			Expect(i.SeekFirst(ctx)).To(BeFalse())
			Expect(i.Valid()).To(BeFalse())
			Expect(i.Close()).To(Succeed())
		},
		Entry("before its last chunk", "memFS", int64(2), false,
			cesium.ErrIteratorClosed),
		Entry("in its last chunk, on disk", "osFS", int64(100), true, nil),
	)

	DescribeTable("Should close cleanly after a read of a channel with no data", func(
		ctx SpecContext,
		held bool,
		keys ...cesium.ChannelKey,
	) {
		db := mustOpenDBOnFS(ctx, fs.NewMem())
		Expect(write(ctx, db, 10*telem.SecondTS, telem.UnaryFrame(
			index, telem.NewSeriesSecondsTSV(10, 11, 12),
		), withIndex(index, data, telem.Int64T)...)).To(Succeed())
		i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds: telem.TimeRangeMax, Channels: keys,
		}))
		Expect(i.SeekFirst(ctx)).To(Equal(held))
		Expect(i.Next(ctx, cesium.AutoSpan)).To(Equal(held))
		Expect(i.SeekLast(ctx)).To(Equal(held))
		Expect(i.Prev(ctx, cesium.AutoSpan)).To(Equal(held))
		Expect(i.SeekFirst(ctx)).To(Equal(held))
		Expect(i.Next(ctx, telem.Second)).To(Equal(held))
		Expect(i.Close()).To(Succeed())
	},
		Entry("alone", false, data),
		Entry("beside its index", true, index, data),
	)

	It("Should read after Run refuses a Close of the DB", func(ctx SpecContext) {
		faulty := WrapFaultyFS(fs.NewMem())
		db := openDBOnFS(ctx, faulty)
		stop := StartRun(db.Run)
		store(ctx, db, index, 10, 12, data)
		i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds: telem.TimeRangeMax, Channels: []cesium.ChannelKey{data},
		}))
		Expect(db.Close(ctx)).To(MatchError(cesium.ErrOpen))
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		Expect(i.Next(ctx, cesium.AutoSpan)).To(BeTrue())
		Expect(int64s(i.Value(), data)).To(Equal([]int64{10, 11, 12}))
		Expect(i.Close()).To(Succeed())
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		Expect(faulty.OpenFiles()).To(BeZero())
	})

	It("Should return a read error from Read", func(ctx SpecContext) {
		faulty := WrapFaultyFS(fs.NewMem())
		db := mustOpenDBOnFS(ctx, faulty)
		store(ctx, db, index, 10, 14, data)
		faulty.SetOptions(WithFailReadAt())
		Expect(db.Read(ctx, telem.TimeRangeMax, index, data)).Error().To(
			MatchError(ErrFault),
		)
	})

	It("Should refuse a chunk size below zero, and then let the DB close", func(
		ctx SpecContext,
	) {
		db := openDBOnFS(ctx, fs.NewMem())
		Expect(db.OpenIterator(cesium.IteratorConfig{
			Bounds:        telem.TimeRangeMax,
			Channels:      []cesium.ChannelKey{data, index},
			AutoChunkSize: -1,
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("auto_chunk_size: must be positive")),
		))
		Expect(db.Close(ctx)).To(Succeed())
	})

	It("Should refuse a read of a closed DB", func(ctx SpecContext) {
		db := openDBOnFS(ctx, fs.NewMem())
		Expect(db.Close(ctx)).To(Succeed())
		Expect(db.OpenIterator(cesium.IteratorConfig{
			Bounds: telem.TimeRangeMax, Channels: []cesium.ChannelKey{data},
		})).Error().To(MatchError(cesium.ErrDBClosed))
		Expect(db.Read(ctx, telem.TimeRangeMax, data)).Error().To(
			MatchError(cesium.ErrDBClosed),
		)
	})
})
