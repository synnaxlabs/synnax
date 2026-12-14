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
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// A delete of v0.62.0 stored a start of 0 or an end of 1 ns for a domain. This check
// changes a DB that holds such domains, some of them with no place, and crashes it at
// each step of each write of its index. The bytes of each domain name the domain, so
// the check knows its range.
var _ = Describe("Check: domains with a lost bound across changes and crashes", func() {
	// Domain i spans 10 s from 10*i s, so domain 0 starts at 0 as stored, and each open
	// hides it until Place finds its range again.
	rangeOf := func(i uint32) telem.TimeRange {
		return (telem.TimeStamp(10*i) * telem.SecondTS).SpanRange(5 * telem.Second)
	}
	const size = 8
	dataOf := func(i uint32) []byte {
		return binary.LittleEndian.AppendUint32([]byte{0xA5, 0x5A, 0xC3, 0x3C}, i)
	}
	// placeAll gives each domain its own range.
	placeAll := func(
		_ context.Context,
		_ telem.TimeRange,
		r domain.RangeReader,
	) (telem.TimeRange, bool, error) {
		b := make([]byte, size)
		if _, err := r.ReadAt(b, 0); err != nil {
			return telem.TimeRange{}, false, err
		}
		return rangeOf(binary.LittleEndian.Uint32(b[4:])), true, nil
	}
	open := func(fs xfs.FS, step string) *domain.DB {
		GinkgoHelper()
		db, err := domain.Open(domain.Config{
			FS: fs,
			// A file holds four domains.
			FileSize:        4 * size,
			GCThreshold:     math.SmallestNonzeroFloat32,
			Instrumentation: PanicLogger(),
		})
		Expect(err).ToNot(HaveOccurred(), step)
		return db
	}
	// gone reports whether the data file of a domain with a lost bound in the index of
	// fs is gone, as a crash can leave it for a domain that the change moved. Place
	// then cannot find the range of that domain. The missing file of another domain
	// must not matter to it.
	gone := func(fs xfs.FS) bool {
		GinkgoHelper()
		b := MustSucceed(xfs.ReadFile(fs, "index.domain"))
		for ; len(b) >= pointerSize; b = b[pointerSize:] {
			if binary.LittleEndian.Uint64(b) != 0 &&
				binary.LittleEndian.Uint64(b[8:]) != 1 {
				continue
			}
			name := fmt.Sprintf("%d.domain", binary.LittleEndian.Uint16(b[16:]))
			if !MustSucceed(fs.Exists(name)) {
				return true
			}
		}
		return false
	}
	// read returns the domains that readers of db see, and expects each of them to have
	// its own range, and each that durable holds its own bytes. A write does not sync
	// its data, so a crash can keep its entry alone.
	read := func(
		ctx SpecContext,
		db *domain.DB,
		durable set.Set[uint32],
		step string,
	) []uint32 {
		GinkgoHelper()
		var found []uint32
		iter := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
		for ok := iter.SeekFirst(ctx); ok; ok = iter.Next() {
			i := uint32(iter.TimeRange().Start / (10 * telem.SecondTS))
			Expect(iter.TimeRange()).To(Equal(rangeOf(i)), step)
			found = append(found, i)
			if !durable.Contains(i) {
				continue
			}
			r := MustSucceed(iter.OpenReader(ctx))
			b := make([]byte, r.Size())
			MustSucceed(r.ReadAt(b, 0))
			Expect(b).To(Equal(dataOf(i)), step)
			Expect(r.Close()).To(Succeed())
		}
		Expect(iter.Close()).To(Succeed())
		return found
	}

	DescribeTable("Should keep the bytes and the entry of each domain",
		// last is the number of domains before the changes.
		func(ctx SpecContext, runKey uint64, last uint32) {
			rnd := rand.New(rand.NewPCG(runKey, 7))
			disk := MustSucceed(fault.New(fault.Config{}))
			db := open(disk, "create")
			// held holds the domains of the DB, and lost those with a lost bound that
			// Place has not placed.
			held, lost := set.New[uint32](), set.New[uint32]()
			for i := range last {
				// An even number stays free for a change.
				if i > 0 && i%2 == 0 && rnd.IntN(4) == 0 {
					continue
				}
				Expect(testutil.WriteDomain(ctx, db, rangeOf(i), dataOf(i))).
					To(Succeed())
				held.Add(i)
			}
			Expect(db.Close()).To(Succeed())
			b := MustSucceed(xfs.ReadFile(disk, "index.domain"))
			Expect(b).To(HaveLen(len(held) * pointerSize))
			for pos, i := range slices.Sorted(maps.Keys(held)) {
				switch {
				case i == 0:
					lost.Add(i)
				case rnd.IntN(8) == 0:
					binary.LittleEndian.PutUint64(b[pos*pointerSize:], 0)
					lost.Add(i)
				case rnd.IntN(8) == 0:
					binary.LittleEndian.PutUint64(b[pos*pointerSize+8:], 1)
					lost.Add(i)
				}
			}
			Expect(xfs.WriteFile(disk, "index.domain", b)).To(Succeed())
			disk.Writeback()

			m := &indexImager{disk: disk, crashes: crashesOf(0.5)[:8], armed: true}
			db = open(indexImageFS{FS: disk, m: m}, "open")
			placed := func() []uint32 {
				return slices.DeleteFunc(
					slices.Sorted(maps.Keys(held)),
					func(i uint32) bool { return lost.Contains(i) },
				)
			}
			Expect(read(ctx, db, held, "open")).To(Equal(placed()))
			Expect(db.Unplaced()).To(HaveLen(len(lost)))

			changes := map[string]func(){
				"place": func() {
					Expect(db.Close()).To(Succeed())
					db = open(indexImageFS{FS: disk, m: m}, "open again")
					if held.Contains(0) {
						lost.Add(0)
					}
					// The index holds the stamps of one domain in two.
					Expect(db.Place(ctx, func(
						ctx context.Context,
						stored telem.TimeRange,
						r domain.RangeReader,
					) (telem.TimeRange, bool, error) {
						tr, ok, err := placeAll(ctx, stored, r)
						i := uint32(tr.Start / (10 * telem.SecondTS))
						if err != nil || !ok || (uint64(i)+runKey)%2 == 0 {
							return telem.TimeRange{}, false, err
						}
						lost.Remove(i)
						return tr, true, nil
					})).To(Succeed())
				},
				"append": func() {
					i := slices.Max(slices.Collect(maps.Keys(held))) + 1
					Expect(testutil.WriteDomain(ctx, db, rangeOf(i), dataOf(i))).
						To(Succeed())
					held.Add(i)
				},
				"insert": func() {
					for i := range last {
						if !held.Contains(i) {
							Expect(testutil.WriteDomain(
								ctx, db, rangeOf(i), dataOf(i),
							)).To(Succeed())
							held.Add(i)
							return
						}
					}
				},
				"delete": func() {
					at := placed()
					if len(at) < 3 {
						return
					}
					i := at[rnd.IntN(len(at))]
					MustSucceed(
						db.Delete(ctx, rangeOf(i), fixedOffset(0), fixedOffset(size)),
					)
					held.Remove(i)
				},
				"compact": func() { Expect(db.GarbageCollect(ctx)).To(Succeed()) },
			}
			names := slices.Sorted(maps.Keys(changes))
			for at := range 8 {
				name := names[rnd.IntN(len(names))]
				// safe holds the domains that no crash in the change may lose. A
				// compaction can lose each visible domain of the file that it replaces.
				safe, before, from := held.Copy(), held.Copy(), len(m.images)
				if name == "compact" {
					safe = lost.Copy()
				}
				changes[name]()
				step := fmt.Sprintf("run key %d, change %d, %s", runKey, at, name)
				Expect(read(ctx, db, held, step)).To(Equal(placed()), step)
				Expect(m.err).ToNot(HaveOccurred())
				eachImage(m.images[from:], func(img indexImage) {
					step := step + ", crash at " + img.step
					after := open(img.disk, step)
					err := after.Place(ctx, placeAll)
					if gone(img.disk) {
						Expect(err).To(Or(Succeed(), MatchError(os.ErrNotExist)), step)
					} else {
						Expect(err).ToNot(HaveOccurred(), step)
						Expect(after.Unplaced()).To(BeEmpty(), step)
					}
					found := read(ctx, after, safe, step)
					Expect(after.Close()).To(Succeed())
					for i := range safe {
						if held.Contains(i) {
							Expect(found).To(ContainElement(i), step)
						}
					}
					for _, i := range found {
						Expect(
							before.Contains(i) || held.Contains(i),
						).To(BeTrue(), step)
					}
				})
				disk.Writeback()
			}
			Expect(db.Close()).To(Succeed())
			db = open(disk, "last open")
			if held.Contains(0) {
				lost.Add(0)
			}
			Expect(read(ctx, db, held, "last open")).To(Equal(placed()))
			Expect(db.Place(ctx, placeAll)).To(Succeed())
			Expect(read(ctx, db, held, "last place")).
				To(Equal(slices.Sorted(maps.Keys(held))))
			Expect(db.Close()).To(Succeed())
		},
		func() []TableEntry {
			entries := make([]TableEntry, 0, 48)
			for runKey := range uint64(48) {
				// The index of 180 domains spans two blocks of the disk.
				last := uint32(10)
				if runKey%4 == 3 {
					last = 180
				}
				entries = append(entries, Entry(
					fmt.Sprintf("run key %d", runKey), runKey, last,
				))
			}
			return entries
		}(),
	)

	It(
		"Should keep the cut of the last domain when its stale copy ends the index",
		func(ctx SpecContext) {
			disk := MustSucceed(fault.New(fault.Config{}))
			db := open(disk, "create")
			for _, i := range []uint32{1, 2} {
				Expect(
					testutil.WriteDomain(ctx, db, rangeOf(i), dataOf(i)),
				).To(Succeed())
			}
			Expect(db.Close()).To(Succeed())
			// v0.62.0 syncs no write of its index, so after a crash the file can hold a
			// domain twice: as it was, and as a delete that lost its end stored it.
			b := MustSucceed(xfs.ReadFile(disk, "index.domain"))
			b = append(b, b[len(b)-pointerSize:]...)
			binary.LittleEndian.PutUint64(b[len(b)-pointerSize+8:], 1)
			Expect(xfs.WriteFile(disk, "index.domain", b)).To(Succeed())

			ranges := func(db *domain.DB) []telem.TimeRange {
				GinkgoHelper()
				var found []telem.TimeRange
				iter := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
				for ok := iter.SeekFirst(ctx); ok; ok = iter.Next() {
					found = append(found, iter.TimeRange())
				}
				Expect(iter.Close()).To(Succeed())
				return found
			}
			db = open(disk, "open")
			Expect(ranges(db)).To(Equal([]telem.TimeRange{rangeOf(1), rangeOf(2)}))
			Expect(db.Unplaced()).To(HaveLen(1))
			cut := (23 * telem.SecondTS).Range(rangeOf(2).End)
			MustSucceed(db.Delete(ctx, cut, fixedOffset(size/2), fixedOffset(size)))
			kept := []telem.TimeRange{rangeOf(1), rangeOf(2).Start.Range(cut.Start)}
			Expect(ranges(db)).To(Equal(kept))
			Expect(db.Close()).To(Succeed())
			db = open(disk, "open again")
			Expect(ranges(db)).To(Equal(kept))
			Expect(db.Close()).To(Succeed())
		},
	)
})
