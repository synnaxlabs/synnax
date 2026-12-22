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
	"fmt"
	"math"
	"os"
	"slices"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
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

	It("Should place a domain in memory when the write of the index fails, and "+
		"write it at the close", func(ctx SpecContext) {
		create(ctx, 1, lost, 10, 20, 30)
		stored := entries()
		db := open()
		hooked.write = func([]byte) error { return ErrFault }
		Expect(db.Place(ctx, at(second))).To(MatchError(ErrFault))
		Expect(read(ctx, db)).To(Equal([]byte{10, 20, 30}))
		Expect(entries()).To(Equal(stored))
		hooked.write = nil
		Expect(db.Close()).To(Succeed())
		Expect(entries()[1]).To(Equal(second))

		db = DeferClose(open())
		Expect(db.Unplaced()).To(BeEmpty())
		Expect(read(ctx, db)).To(Equal([]byte{10, 20, 30}))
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
				GinkgoHelper()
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

	none := func(
		context.Context,
		telem.TimeRange,
		domain.RangeReader,
	) (telem.TimeRange, bool, error) {
		return telem.TimeRange{}, false, nil
	}
	fails := func(
		context.Context,
		telem.TimeRange,
		domain.RangeReader,
	) (telem.TimeRange, bool, error) {
		return telem.TimeRange{}, false, ErrFault
	}
	// later finds no range, but the next open can find one.
	later := func(
		context.Context,
		telem.TimeRange,
		domain.RangeReader,
	) (telem.TimeRange, bool, error) {
		return telem.TimeRange{}, true, nil
	}
	// misfit returns a locator for samples in tr that no open can place.
	misfit := func(tr telem.TimeRange) placer {
		return func(
			context.Context,
			telem.TimeRange,
			domain.RangeReader,
		) (telem.TimeRange, bool, error) {
			return tr, false, nil
		}
	}

	// gap is the time between the domains beside lost.
	gap := (11 * telem.SecondTS).Range(lost.End)
	// needsStamps matches the refusal of CheckUnplaced for the domain lost at place.
	needsStamps := func(place telem.TimeRange) types.GomegaMatcher {
		return MatchError(ContainSubstring(fmt.Sprintf(
			"cannot delete the timestamps of the domain %v, which is out of reads but "+
				"can come back at the next open: delete all of %v from this channel "+
				"first, or restart the Core to read it again",
			lost,
			place,
		)))
	}

	Describe("UnplacedIn", func() {
		const (
			inside = iota
			stays
			refused
		)
		var (
			// The sample of the domain with a lost end is 2 ns after its start.
			late = at((cut.Start + 2).Range(cut.Start + 3))
			both = telem.TimeStamp(0).Range(1)
			all  = []telem.TimeStamp{10, 20, 30}
		)

		DescribeTable("Should tell if a delete removes a domain, leaves it, or fails",
			func(
				ctx SpecContext,
				i int,
				stored telem.TimeRange,
				starts []telem.TimeStamp,
				find placer,
				tr telem.TimeRange,
				want int,
			) {
				create(ctx, i, stored, starts...)
				before := entries()
				db := DeferClose(open())
				unplaced := db.Unplaced()
				Expect(unplaced).To(HaveLen(1))
				switch want {
				case inside:
					Expect(db.UnplacedIn(ctx, tr, find)).To(Equal(unplaced))
				case stays:
					Expect(db.UnplacedIn(ctx, tr, find)).To(BeEmpty())
				default:
					Expect(db.UnplacedIn(ctx, tr, find)).Error().To(MatchError(
						SatisfyAll(
							ContainSubstring(stored.String()),
							MatchRegexp(
								"delete all of .+, or restart the Core and delete again",
							),
						),
					))
				}
				Expect(db.Unplaced()).To(Equal(unplaced))
				Expect(entries()).To(Equal(before))
				Expect(hooked.replaces.Load()).To(BeZero())
			},
			Entry("with a lost start, over its range",
				1, lost, all, at(second), second, inside),
			Entry("with a lost start, over the end of its range",
				1, lost, all, at(second),
				(second.Start+1).Range(telem.TimeStampMax), refused),
			Entry("with a lost start, over the start of its range",
				1, lost, all, at(second),
				telem.TimeStamp(0).Range(second.End-1), refused),
			Entry("with a lost start, before its range",
				1, lost, all, at(second),
				telem.TimeStamp(0).Range(second.Start), stays),
			Entry("with a lost start, after its range",
				1, lost, all, at(second),
				second.End.Range(telem.TimeStampMax), stays),
			Entry("with a lost start, at an empty range in its range",
				1, lost, all, at(second), (second.Start+1).SpanRange(0), stays),
			Entry("with a lost start that another domain took, before that domain",
				1, lost, all, at((20*telem.SecondTS).Range(30*telem.SecondTS+1)),
				second, stays),
			Entry("with a lost start that another domain took, over that domain",
				1, lost, all, at((20*telem.SecondTS).Range(30*telem.SecondTS+1)),
				(30*telem.SecondTS).SpanRange(telem.Second), refused),
			Entry("with a lost start that another domain took, after that domain",
				1, lost, all, at((10*telem.SecondTS).Range(21*telem.SecondTS)),
				second, stays),

			Entry("with a lost start and no range, over the gap",
				1, lost, all, none, (11*telem.SecondTS).Range(lost.End), inside),
			Entry("with a lost start and no range, from 1 ns after the gap starts",
				1, lost, all, none, (11*telem.SecondTS+1).Range(lost.End), stays),
			Entry("with a lost start and no range, to 1 ns before the gap ends",
				1, lost, all, none, (11*telem.SecondTS).Range(lost.End-1), stays),
			Entry("with a lost start, no range, and no domain before it, from 0",
				0, lost, all[1:], none, telem.TimeRangeMax, inside),
			Entry("with a lost start, no range, and no domain before it, from 1 ns",
				0, lost, all[1:], none,
				telem.TimeStamp(1).Range(telem.TimeStampMax), stays),

			Entry("with a lost start that does not read, over the gap",
				1, lost, all, fails, (11*telem.SecondTS).Range(lost.End), inside),
			Entry("with a lost start that does not read, over a part of the gap",
				1, lost, all, fails, second, refused),
			Entry("with a lost start that does not read, over the domain before it",
				1, lost, all, fails, (10*telem.SecondTS).SpanRange(telem.Second),
				refused),
			Entry("with a lost start that does not read, to 1 ns before the gap starts",
				1, lost, all, fails, telem.TimeStamp(0).Range(11*telem.SecondTS-1),
				stays),
			Entry("with a lost start that does not read, after its end",
				1, lost, all, fails, (lost.End+1).Range(telem.TimeStampMax), stays),

			Entry("with a lost start that can read later, over the gap",
				1, lost, all, later, (11*telem.SecondTS).Range(lost.End), inside),
			Entry("with a lost start that can read later, over a part of the gap",
				1, lost, all, later, second, refused),

			Entry("with samples past its end, over the samples",
				1, lost, all, misfit(second.Start.Range(second.End+5)),
				second.Start.Range(second.End+5), inside),
			Entry("with samples past its end, over the gap",
				1, lost, all, misfit(second.Start.Range(second.End+5)),
				(11*telem.SecondTS).Range(lost.End), stays),
			Entry("with both bounds lost, over its samples",
				1, both, all, misfit(second), second, inside),
			Entry("with both bounds lost, before its samples",
				1, both, all, misfit(second),
				telem.TimeStamp(0).Range(second.Start), stays),
			Entry("with both bounds lost and no range, over all time",
				1, both, all, none, telem.TimeRangeMax, inside),
			Entry("with both bounds lost and no range, from 1 ns on",
				1, both, all, none,
				telem.TimeStamp(1).Range(telem.TimeStampMax), stays),
			Entry("with both bounds lost, that does not read, over a later time",
				1, both, all, fails, second, refused),

			Entry("with a lost end, over its sample",
				1, cut, all, late, (cut.Start+2).Range(cut.Start+3), inside),
			Entry("with a lost end, to its sample",
				1, cut, all, late, telem.TimeStamp(0).Range(cut.Start+2), stays),
			Entry("with a lost end, from 1 ns after its sample",
				1, cut, all, late, (cut.Start+3).Range(telem.TimeStampMax), stays),

			Entry("with a lost end and no range, over the gap",
				1, cut, all, none, cut.Start.Range(30*telem.SecondTS), inside),
			Entry("with a lost end and no range, from 1 ns after the gap starts",
				1, cut, all, none, (cut.Start+1).Range(telem.TimeStampMax), stays),
			Entry("with a lost end and no range, to 1 ns before the gap ends",
				1, cut, all, none, cut.Start.Range(30*telem.SecondTS-1), stays),
			Entry("with a lost end, no range, and no domain after it, over all time",
				1, cut, all[:2], none, telem.TimeRangeMax, inside),
			Entry("with a lost end, no range, and no domain after it, to a later time",
				1, cut, all[:2], none, cut.Start.Range(telem.TimeStampMax-1), stays),

			Entry("with a lost end that does not read, over the gap",
				1, cut, all, fails, cut.Start.Range(30*telem.SecondTS), inside),
			Entry("with a lost end that does not read, over a part of the gap",
				1, cut, all, fails, cut.Start.SpanRange(telem.Second), refused),
			Entry("with a lost end that does not read, from the domain after it",
				1, cut, all, fails, (30*telem.SecondTS).SpanRange(telem.Second),
				refused),
			Entry("with a lost end that does not read, to 1 ns before the gap starts",
				1, cut, all, fails, telem.TimeStamp(0).Range(cut.Start-1), stays),
		)

		It("Should end a gap only at a domain that has a place and left room", func(
			ctx SpecContext,
		) {
			create(ctx, 1, telem.TimeStamp(0).Range(16*telem.SecondTS), 10, 15, 20)
			setEntry(2, lost)
			db := DeferClose(open())
			unplaced := db.Unplaced()
			Expect(unplaced).To(HaveLen(2))
			// No writer sees the last domain, so this write ends where it does.
			writeDomain(
				ctx,
				db,
				(20500 * telem.MillisecondTS).Range(lost.End),
				[]byte{1, 1, 1, 1},
			)
			Expect(db.UnplacedIn(
				ctx,
				(16 * telem.SecondTS).Range(telem.TimeStampMax),
				none,
			)).To(BeEmpty())
			Expect(db.UnplacedIn(
				ctx,
				(11 * telem.SecondTS).Range(telem.TimeStampMax),
				none,
			)).To(Equal(unplaced))
		})

		It("Should not end a gap at a domain that starts where the gap does", func(
			ctx SpecContext,
		) {
			create(ctx, 1, cut, 10, 20, 30)
			db := DeferClose(open())
			unplaced := db.Unplaced()
			Expect(unplaced).To(HaveLen(1))
			taker := cut.Start.SpanRange(telem.Second)
			writeDomain(ctx, db, taker, []byte{1, 1, 1, 1})
			Expect(db.UnplacedIn(ctx, taker, none)).To(BeEmpty())
			Expect(db.UnplacedIn(ctx, cut.Start.Range(30*telem.SecondTS), none)).
				To(Equal(unplaced))
		})

		It("Should leave a domain whose data file is gone", func(ctx SpecContext) {
			create(ctx, 1, lost, 10, 20, 30)
			b := MustSucceed(xfs.ReadFile(hooked.FS, "index.domain"))
			binary.LittleEndian.PutUint16(b[26+16:], 9)
			Expect(xfs.WriteFile(hooked.FS, "index.domain", b)).To(Succeed())
			db := DeferClose(open())
			Expect(db.UnplacedIn(ctx, second, at(second))).To(BeEmpty())
			Expect(db.UnplacedIn(ctx, telem.TimeRangeMax, at(second))).
				To(Equal(db.Unplaced()))
		})

		It("Should wrap the error of the search in the refusal", func(
			ctx SpecContext,
		) {
			create(ctx, 1, lost, 10, 20, 30)
			db := DeferClose(open())
			Expect(db.UnplacedIn(ctx, second, fails)).Error().
				To(MatchError(ErrFault))
		})
	})

	Describe("CheckUnplaced", func() {
		DescribeTable("Should fail when samples that can come back are in the range",
			func(
				ctx SpecContext,
				find placer,
				tr telem.TimeRange,
				want types.GomegaMatcher,
			) {
				create(ctx, 1, lost, 10, 20, 30)
				before := entries()
				db := DeferClose(open())
				Expect(db.CheckUnplaced(ctx, tr, find)).To(want)
				Expect(db.Unplaced()).To(HaveLen(1))
				Expect(entries()).To(Equal(before))
			},
			Entry("over all of them", at(second), second, needsStamps(second)),
			Entry("over a part of them", at(second),
				(second.Start+1).Range(second.End-1), needsStamps(second)),
			Entry("before them", at(second),
				telem.TimeStamp(0).Range(second.Start), Succeed()),
			Entry("after them", at(second),
				second.End.Range(telem.TimeStampMax), Succeed()),
			Entry("over samples that no open can place", misfit(second), second,
				Succeed()),
			Entry("over the gap of samples with no known range", none, gap, Succeed()),
			Entry("over the gap of samples that can read later", later, gap,
				needsStamps(gap)),
			Entry("over a part of the gap of samples that can read later", later,
				second, needsStamps(gap)),
			Entry("after the gap of samples that can read later", later,
				(lost.End+1).Range(telem.TimeStampMax), Succeed()),
			Entry("over the gap of samples that did not read", fails, gap,
				SatisfyAll(needsStamps(gap), MatchError(ErrFault))),
		)

		It("Should succeed when the data file is gone", func(ctx SpecContext) {
			create(ctx, 1, lost, 10, 20, 30)
			b := MustSucceed(xfs.ReadFile(hooked.FS, "index.domain"))
			binary.LittleEndian.PutUint16(b[26+16:], 9)
			Expect(xfs.WriteFile(hooked.FS, "index.domain", b)).To(Succeed())
			db := DeferClose(open())
			Expect(db.CheckUnplaced(ctx, telem.TimeRangeMax, at(second))).To(Succeed())
		})
	})

	Describe("DeleteUnplaced", func() {
		It("Should remove only the given domains, and free their bytes", func(
			ctx SpecContext,
		) {
			create(ctx, 1, telem.TimeStamp(0).Range(16*telem.SecondTS), 10, 15, 20, 30)
			setEntry(2, cut)
			before := entries()
			db := open()
			unplaced := db.Unplaced()
			Expect(unplaced).To(HaveLen(2))
			Expect(db.DeleteUnplaced(unplaced[:1])).To(Succeed())
			Expect(db.Unplaced()).To(Equal(unplaced[1:]))
			Expect(entries()).To(Equal(slices.Delete(before, 1, 2)))
			Expect(read(ctx, db)).To(Equal([]byte{10, 30}))
			Expect(db.Close()).To(Succeed())

			db = DeferClose(open())
			Expect(db.Unplaced()).To(Equal(unplaced[1:]))
			Expect(db.DeleteUnplaced(unplaced[1:])).To(Succeed())
			Expect(db.GarbageCollect(ctx)).To(Succeed())
			Expect(MustSucceed(hooked.Stat("1.domain")).Size()).
				To(BeEquivalentTo(8))
			Expect(read(ctx, db)).To(Equal([]byte{10, 30}))
		})

		It("Should not write the index when it gets no domain", func(
			ctx SpecContext,
		) {
			create(ctx, 1, lost, 10, 20, 30)
			db := DeferClose(open())
			Expect(db.DeleteUnplaced(nil)).To(Succeed())
			Expect(hooked.replaces.Load()).To(BeZero())
			Expect(db.Unplaced()).To(HaveLen(1))
		})

		It("Should save the removal with the next write after one that fails", func(
			ctx SpecContext,
		) {
			create(ctx, 1, lost, 10, 20, 30)
			before := entries()
			db := DeferClose(open())
			hooked.write = func([]byte) error { return ErrFault }
			Expect(db.DeleteUnplaced(db.Unplaced())).To(MatchError(ErrFault))
			Expect(entries()).To(Equal(before))
			hooked.write = nil
			write(ctx, db, 40)
			Expect(entries()).To(Equal([]telem.TimeRange{
				before[0],
				before[2],
				(40 * telem.SecondTS).SpanRange(telem.Second),
			}))
		})
	})
})
