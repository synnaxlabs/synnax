// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain_test

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"slices"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Place", func() {
	// Each domain holds four bytes, all of its start in seconds. lost has the start of
	// the domain at 20 s set to 0, and cut the end of it set to 1 ns.
	var (
		hooked   *hookedFS
		fileSize telem.Size
		errs     chan error
		lost     = telem.TimeStamp(0).Range(21 * telem.SecondTS)
		cut      = (20 * telem.SecondTS).Range(1)
		second   = (20 * telem.SecondTS).SpanRange(telem.Second)
	)
	open := func() *domain.DB {
		GinkgoHelper()
		return MustSucceed(domain.Open(domain.Config{
			FS:              hooked,
			FileSize:        fileSize,
			GCThreshold:     math.SmallestNonzeroFloat32,
			Instrumentation: PanicLogger(),
			ErrorHandler:    func(err error) { errs <- err },
		}))
	}
	write := func(ctx SpecContext, db *domain.DB, start telem.TimeStamp) {
		GinkgoHelper()
		writeDomain(
			ctx,
			db,
			(start * telem.SecondTS).SpanRange(telem.Second),
			slices.Repeat([]byte{byte(start)}, 4),
		)
	}
	// entries returns the time ranges of the index file, in order.
	entries := func() []telem.TimeRange {
		GinkgoHelper()
		b := MustSucceed(xfs.ReadFile(hooked.FS, "index.domain"))
		Expect(len(b) % 26).To(BeZero())
		var ranges []telem.TimeRange
		for ; len(b) > 0; b = b[26:] {
			ranges = append(ranges, telem.TimeRange{
				Start: telem.TimeStamp(binary.LittleEndian.Uint64(b)),
				End:   telem.TimeStamp(binary.LittleEndian.Uint64(b[8:])),
			})
		}
		return ranges
	}
	// setEntry stores tr as the range of entry i of the index file.
	setEntry := func(i int, tr telem.TimeRange) {
		GinkgoHelper()
		b := MustSucceed(xfs.ReadFile(hooked.FS, "index.domain"))
		binary.LittleEndian.PutUint64(b[i*26:], uint64(tr.Start))
		binary.LittleEndian.PutUint64(b[i*26+8:], uint64(tr.End))
		Expect(xfs.WriteFile(hooked.FS, "index.domain", b)).To(Succeed())
	}
	// create writes a domain at each start, then stores tr for the one at entry i.
	create := func(
		ctx SpecContext,
		i int,
		tr telem.TimeRange,
		starts ...telem.TimeStamp,
	) {
		GinkgoHelper()
		db := open()
		for _, start := range starts {
			write(ctx, db, start)
		}
		Expect(db.Close()).To(Succeed())
		setEntry(i, tr)
	}
	read := func(ctx SpecContext, db *domain.DB) []byte {
		GinkgoHelper()
		return slices.Compact(MustSucceed(
			testutil.ReadDomain(ctx, db, telem.TimeRangeMax),
		))
	}
	type placer = func(
		context.Context,
		telem.TimeRange,
		domain.RangeReader,
	) (telem.TimeRange, bool, error)
	// at returns a placer that gives every domain the range tr.
	at := func(tr telem.TimeRange) placer {
		return func(
			context.Context,
			telem.TimeRange,
			domain.RangeReader,
		) (telem.TimeRange, bool, error) {
			return tr, true, nil
		}
	}
	BeforeEach(func() {
		hooked = &hookedFS{FS: xfs.NewMem()}
		fileSize = 40 * telem.Byte
		errs = make(chan error, 4)
	})

	DescribeTable(
		"Should keep a domain with a lost bound out of reads until it has a place",
		func(
			ctx SpecContext,
			i int,
			stored telem.TimeRange,
			starts []telem.TimeStamp,
			others []byte,
		) {
			create(ctx, i, stored, starts...)
			db := open()
			Expect(db.Unplaced()).To(Equal([]domain.Unplaced{
				{TimeRange: stored, File: "1.domain", Size: 4},
			}))
			Expect(errs).ToNot(Receive())
			Expect(read(ctx, db)).To(Equal(others))
			Expect(db.Size()).To(Equal(telem.Size(4 * len(others))))

			Expect(db.Place(ctx, func(
				_ context.Context,
				tr telem.TimeRange,
				r domain.RangeReader,
			) (telem.TimeRange, bool, error) {
				Expect(tr).To(Equal(stored))
				b := make([]byte, r.Size())
				MustSucceed(r.ReadAt(b, 0))
				Expect(b).To(Equal([]byte{20, 20, 20, 20}))
				return second, true, nil
			})).To(Succeed())
			Expect(db.Unplaced()).To(BeEmpty())
			all := make([]byte, len(starts))
			for i, start := range starts {
				all[i] = byte(start)
			}
			Expect(read(ctx, db)).To(Equal(all))
			Expect(db.Size()).To(Equal(telem.Size(4 * len(all))))
			Expect(hooked.replaces.Load()).To(BeEquivalentTo(1))
			Expect(db.Close()).To(Succeed())

			db = DeferClose(open())
			Expect(db.Unplaced()).To(BeEmpty())
			Expect(read(ctx, db)).To(Equal(all))
			Expect(entries()[i]).To(Equal(second))
		},
		Entry("with a lost start, first",
			0, lost, []telem.TimeStamp{20, 30}, []byte{30}),
		Entry("with a lost start, between two",
			1, lost, []telem.TimeStamp{10, 20, 30}, []byte{10, 30}),
		Entry("with a lost start, last",
			1, lost, []telem.TimeStamp{10, 20}, []byte{10}),
		Entry("with a lost start, alone",
			0, lost, []telem.TimeStamp{20}, nil),
		Entry("with a lost end, first",
			0, cut, []telem.TimeStamp{20, 30}, []byte{30}),
		Entry("with a lost end, between two",
			1, cut, []telem.TimeStamp{10, 20, 30}, []byte{10, 30}),
	)

	It("Should write the index once for two domains", func(ctx SpecContext) {
		create(ctx, 0, lost, 20, 30, 40)
		setEntry(1, telem.TimeStamp(0).Range(31*telem.SecondTS))
		db := DeferClose(open())
		Expect(db.Place(ctx, func(
			_ context.Context,
			tr telem.TimeRange,
			_ domain.RangeReader,
		) (telem.TimeRange, bool, error) {
			return (tr.End - telem.SecondTS).Range(tr.End), true, nil
		})).To(Succeed())
		Expect(read(ctx, db)).To(Equal([]byte{20, 30, 40}))
		Expect(hooked.replaces.Load()).To(BeEquivalentTo(1))
	})

	It("Should not write the index for a start of 0 that is right", func(
		ctx SpecContext,
	) {
		create(ctx, 0, lost, 20)
		db := DeferClose(open())
		Expect(db.Place(ctx, at(lost))).To(Succeed())
		Expect(read(ctx, db)).To(Equal([]byte{20}))
		Expect(hooked.replaces.Load()).To(BeZero())
		write(ctx, db, 30)
		Expect(entries()).To(Equal([]telem.TimeRange{
			lost,
			(30 * telem.SecondTS).SpanRange(telem.Second),
		}))
	})

	It("Should not call for a place when no domain needs one", func(ctx SpecContext) {
		create(ctx, 0, second, 20)
		db := DeferClose(open())
		Expect(db.Place(ctx, func(
			context.Context,
			telem.TimeRange,
			domain.RangeReader,
		) (telem.TimeRange, bool, error) {
			Fail("found a place for a whole domain")
			return telem.TimeRange{}, false, nil
		})).To(Succeed())
	})

	DescribeTable("Should keep a domain that has no place, and its entry",
		func(ctx SpecContext, find placer, match OmegaMatcher) {
			create(ctx, 1, lost, 10, 20, 30)
			stored := entries()
			db := open()
			Expect(db.Place(ctx, find)).To(match)
			Expect(db.Unplaced()).To(HaveLen(1))
			Expect(read(ctx, db)).To(Equal([]byte{10, 30}))
			Expect(db.Close()).To(Succeed())
			Expect(hooked.replaces.Load()).To(BeZero())
			Expect(entries()).To(Equal(stored))
		},
		Entry("when no range fits it", func(
			context.Context,
			telem.TimeRange,
			domain.RangeReader,
		) (telem.TimeRange, bool, error) {
			return second, false, nil
		}, Succeed()),
		Entry("when its range overlaps another domain",
			at((20*telem.SecondTS).Range(30*telem.SecondTS+1)), Succeed()),
		Entry("when the search for its range fails", func(
			context.Context,
			telem.TimeRange,
			domain.RangeReader,
		) (telem.TimeRange, bool, error) {
			return second, true, ErrFault
		}, MatchError(ErrFault)),
	)

	It("Should place a domain in memory when the write of the index fails", func(
		ctx SpecContext,
	) {
		create(ctx, 1, lost, 10, 20, 30)
		stored := entries()
		db := open()
		hooked.write = func([]byte) error { return ErrFault }
		Expect(db.Place(ctx, at(second))).To(MatchError(ErrFault))
		Expect(read(ctx, db)).To(Equal([]byte{10, 20, 30}))
		hooked.write = nil
		Expect(db.Close()).To(Succeed())
		Expect(entries()).To(Equal(stored))

		db = DeferClose(open())
		Expect(db.Place(ctx, at(second))).To(Succeed())
		Expect(read(ctx, db)).To(Equal([]byte{10, 20, 30}))
		Expect(entries()[1]).To(Equal(second))
	})

	Describe("A domain with no place", func() {
		span := func(start telem.TimeStamp) telem.TimeRange {
			return (start * telem.SecondTS).SpanRange(telem.Second)
		}
		It("Should stay in the file when a commit writes in place", func(
			ctx SpecContext,
		) {
			create(ctx, 1, lost, 10, 20, 30)
			db := DeferClose(open())
			w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
				Start:            40 * telem.SecondTS,
				EnableAutoCommit: new(false),
			}))
			for _, end := range []telem.TimeStamp{41, 42, 43} {
				MustSucceed(w.Write([]byte{40}))
				Expect(w.CommitPrefix(ctx, end*telem.SecondTS, w.Len(), nil)).
					To(Succeed())
				Expect(entries()).To(Equal([]telem.TimeRange{
					span(10),
					lost,
					span(30),
					(40 * telem.SecondTS).Range(end * telem.SecondTS),
				}))
			}
			Expect(w.Close()).To(Succeed())
			Expect(hooked.replaces.Load()).To(BeZero())
		})

		It("Should stay in the file when it is the last entry", func(ctx SpecContext) {
			create(ctx, 1, lost, 10, 20)
			db := DeferClose(open())
			write(ctx, db, 30)
			Expect(hooked.replaces.Load()).To(BeZero())
			Expect(entries()).To(Equal([]telem.TimeRange{span(10), lost, span(30)}))
		})

		It("Should stay in the file when it is the only entry", func(ctx SpecContext) {
			create(ctx, 0, cut, 20)
			db := DeferClose(open())
			// The write starts where the entry of the domain does.
			write(ctx, db, 20)
			Expect(hooked.replaces.Load()).To(BeZero())
			Expect(entries()).To(Equal([]telem.TimeRange{cut, span(20)}))
		})

		It("Should stay in the file when Open drops the entry before it", func(
			ctx SpecContext,
		) {
			create(ctx, 2, cut, 10, 15, 20)
			setEntry(1, span(5))
			db := DeferClose(open())
			Expect(errs).To(Receive(
				MatchError(ContainSubstring("dropped 1 of 3 domain pointers")),
			))
			// The write goes to the position of the entry, and starts where it does.
			write(ctx, db, 20)
			Expect(entries()).To(Equal([]telem.TimeRange{span(10), cut, span(20)}))
		})

		It("Should keep its position when a delete replaces the file", func(
			ctx SpecContext,
		) {
			create(ctx, 1, lost, 10, 20, 30, 40)
			db := DeferClose(open())
			MustSucceed(db.Delete(
				ctx,
				span(30),
				fixedOffsetAndTimeStamp(0, 30*telem.SecondTS),
				fixedOffsetAndTimeStamp(0, 31*telem.SecondTS),
			))
			Expect(hooked.replaces.Load()).To(BeEquivalentTo(1))
			Expect(entries()).To(Equal([]telem.TimeRange{span(10), lost, span(40)}))
			write(ctx, db, 50)
			Expect(hooked.replaces.Load()).To(BeEquivalentTo(1))
			Expect(entries()).To(Equal(
				[]telem.TimeRange{span(10), lost, span(40), span(50)},
			))
		})

		It("Should stay after a domain that starts at 0 when a delete cuts that one",
			func(ctx SpecContext) {
				create(ctx, 1, lost, 0, 20)
				zero := span(0)
				db := DeferClose(open())
				Expect(db.Place(ctx, func(
					_ context.Context,
					stored telem.TimeRange,
					_ domain.RangeReader,
				) (telem.TimeRange, bool, error) {
					return stored, stored == zero, nil
				})).To(Succeed())
				half := 500 * telem.MillisecondTS
				MustSucceed(db.Delete(
					ctx,
					half.Range(zero.End),
					fixedOffsetAndTimeStamp(2, half),
					fixedOffsetAndTimeStamp(4, zero.End),
				))
				Expect(entries()).To(Equal([]telem.TimeRange{
					telem.TimeStamp(0).Range(half),
					lost,
				}))
			})

		It("Should stay when a delete removes every other domain", func(
			ctx SpecContext,
		) {
			create(ctx, 1, lost, 10, 20, 30)
			db := DeferClose(open())
			MustSucceed(db.Delete(
				ctx,
				telem.TimeRangeMax,
				fixedOffsetAndTimeStamp(0, 10*telem.SecondTS),
				fixedOffsetAndTimeStamp(0, 31*telem.SecondTS),
			))
			Expect(entries()).To(Equal([]telem.TimeRange{lost}))
		})

		It("Should stay in the file after a failed write", func(ctx SpecContext) {
			create(ctx, 1, lost, 10, 20, 30)
			db := DeferClose(open())
			hooked.write = func([]byte) error { return ErrFault }
			Expect(testutil.WriteDomain(ctx, db, span(40), []byte{40, 40, 40, 40})).
				To(MatchError(ErrFault))
			hooked.write = nil
			write(ctx, db, 50)
			Expect(entries()).To(Equal(
				[]telem.TimeRange{span(10), lost, span(30), span(40), span(50)},
			))
		})

		It("Should stay when a delete replaces the file and its data file is gone",
			func(ctx SpecContext) {
				create(ctx, 1, lost, 10, 20, 30)
				b := MustSucceed(xfs.ReadFile(hooked.FS, "index.domain"))
				binary.LittleEndian.PutUint16(b[26+16:], 9)
				Expect(xfs.WriteFile(hooked.FS, "index.domain", b)).To(Succeed())
				db := DeferClose(open())
				Expect(db.Place(ctx, at(second))).To(MatchError(os.ErrNotExist))
				MustSucceed(db.Delete(
					ctx,
					span(10),
					fixedOffsetAndTimeStamp(0, 10*telem.SecondTS),
					fixedOffsetAndTimeStamp(0, 11*telem.SecondTS),
				))
				Expect(entries()).To(Equal([]telem.TimeRange{lost, span(30)}))
			})

		It("Should stay when a compaction waits for a write that fails", func(
			ctx SpecContext,
		) {
			// Each domain fills a data file of its own, and the delete leaves none in
			// the first file, so the compaction empties that one.
			fileSize = 4 * telem.Byte
			create(ctx, 1, lost, 10, 20)
			db := DeferClose(open())
			MustSucceed(db.Delete(
				ctx,
				span(10),
				fixedOffsetAndTimeStamp(0, 10*telem.SecondTS),
				fixedOffsetAndTimeStamp(0, 11*telem.SecondTS),
			))
			var (
				entered  = make(chan struct{}, 1)
				released = make(chan struct{})
				blocked  atomic.Bool
			)
			hooked.write = func([]byte) error {
				if blocked.Swap(true) {
					return nil
				}
				entered <- struct{}{}
				<-released
				return ErrFault
			}
			w := MustSucceed(db.OpenWriter(ctx, domain.WriterConfig{
				Start:            40 * telem.SecondTS,
				EnableAutoCommit: new(false),
			}))
			MustSucceed(w.Write([]byte{40}))
			committed, collected := make(chan error, 1), make(chan error, 1)
			go func() {
				committed <- w.CommitPrefix(ctx, 41*telem.SecondTS, w.Len(), nil)
			}()
			Eventually(entered).Should(Receive())
			go func() { collected <- db.GarbageCollect(ctx) }()
			Consistently(collected, 200*time.Millisecond).ShouldNot(Receive())
			close(released)
			Eventually(committed).Should(Receive(MatchError(ErrFault)))
			Eventually(collected).Should(Receive(BeNil()))
			Expect(entries()).To(Equal([]telem.TimeRange{lost, span(40)}))
			Expect(w.Close()).To(Succeed())
		})

		It("Should keep its bytes through a compaction until it has a place", func(
			ctx SpecContext,
		) {
			create(ctx, 1, lost, 10, 20, 30)
			db := open()
			MustSucceed(db.Delete(
				ctx,
				span(10),
				fixedOffsetAndTimeStamp(0, 10*telem.SecondTS),
				fixedOffsetAndTimeStamp(0, 11*telem.SecondTS),
			))
			size := func() int64 {
				return MustSucceed(hooked.Stat("1.domain")).Size()
			}
			Expect(db.GarbageCollect(ctx)).To(Succeed())
			Expect(size()).To(BeEquivalentTo(12))
			Expect(db.Close()).To(Succeed())

			db = DeferClose(open())
			Expect(db.Place(ctx, at(second))).To(Succeed())
			Expect(db.GarbageCollect(ctx)).To(Succeed())
			Expect(size()).To(BeEquivalentTo(8))
			Expect(read(ctx, db)).To(Equal([]byte{20, 30}))
		})
	})
})
