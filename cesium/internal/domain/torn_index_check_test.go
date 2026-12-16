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
	"bytes"
	"encoding/binary"
	"fmt"
	"maps"
	"os"
	"path"
	"runtime"
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// crashesOf returns a crash config for each of 16 run keys that keeps each block of a
// write that is not durable at the rate 0.5, with torn as the chance that a kept block
// keeps only a prefix of its new bytes. Half of the configs keep each directory entry,
// and half keep each at the rate 0.5.
func crashesOf(torn float64) []fault.CrashConfig {
	const keys = 16
	cfgs := make([]fault.CrashConfig, 0, keys)
	for key := range uint64(keys) {
		entries := 1.0
		if key%2 == 1 {
			entries = 0.5
		}
		cfgs = append(cfgs, fault.CrashConfig{
			RunKey:            key,
			EntrySurvivalRate: entries,
			DataSurvivalRate:  0.5,
			TornRate:          torn,
		})
	}
	return cfgs
}

// indexImage is a crash image of a disk after one step of a persist of the index.
type indexImage struct {
	disk *fault.FS
	step string
}

// indexImager takes a crash image of disk for each of crashes after each change to the
// index while armed.
type indexImager struct {
	disk    *fault.FS
	err     error
	crashes []fault.CrashConfig
	images  []indexImage
	mu      sync.Mutex
	armed   bool
}

func (m *indexImager) take(step string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.armed {
		return
	}
	for i, cfg := range m.crashes {
		image, err := m.disk.Crash(cfg)
		if err != nil {
			m.err = errors.Join(m.err, err)
			continue
		}
		m.images = append(m.images, indexImage{
			disk: image,
			step: fmt.Sprintf("%s, crash %d", step, i),
		})
	}
}

// eachImage calls f on each of images, on GOMAXPROCS goroutines, and returns once every
// call returns.
func eachImage(images []indexImage, f func(indexImage)) {
	GinkgoHelper()
	var (
		wg   sync.WaitGroup
		next = make(chan indexImage)
	)
	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for img := range next {
				func() {
					defer GinkgoRecover()
					f(img)
				}()
			}
		})
	}
	for _, img := range images {
		next <- img
	}
	close(next)
	wg.Wait()
}

// isIndex reports whether name is the index file or the temporary file that replaces
// it.
func isIndex(name string) bool {
	base := path.Base(name)
	return base == "index.domain" || base == "index.domain.tmp"
}

// indexImageFS calls its imager after each write, sync, and truncate of an index file,
// and after each rename, remove, and directory sync.
type indexImageFS struct {
	xfs.FS
	m *indexImager
}

func (f indexImageFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !isIndex(name) {
		return file, err
	}
	return indexImageFile{File: file, m: f.m, name: name}, nil
}

func (f indexImageFS) Rename(from, to string) error {
	err := f.FS.Rename(from, to)
	f.m.take("rename of " + from)
	return err
}

func (f indexImageFS) Remove(name string) error {
	err := f.FS.Remove(name)
	f.m.take("remove of " + name)
	return err
}

func (f indexImageFS) SyncDir(name string) error {
	err := f.FS.SyncDir(name)
	f.m.take("sync of the directory")
	return err
}

type indexImageFile struct {
	xfs.File
	m    *indexImager
	name string
}

func (f indexImageFile) Write(p []byte) (int, error) {
	n, err := f.File.Write(p)
	f.m.take("write of " + f.name)
	return n, err
}

func (f indexImageFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(p, off)
	f.m.take("write of " + f.name)
	return n, err
}

func (f indexImageFile) Truncate(size int64) error {
	err := f.File.Truncate(size)
	f.m.take("truncate of " + f.name)
	return err
}

func (f indexImageFile) Sync() error {
	err := f.File.Sync()
	f.m.take("sync of " + f.name)
	return err
}

// readDomain is the time range and the bytes of one domain that a DB reads.
type readDomain struct {
	tr   telem.TimeRange
	data string
}

// tornCase is a change to a DB of plain domains that persists the index in a way that a
// crash can tear.
type tornCase struct {
	// change makes the change. It calls arm, which makes the disk durable, once the
	// steps that the crash images cover begin.
	change func(ctx SpecContext, db *domain.DB, arm func())
	// may lists each domain that the change can leave, beside the plain domains.
	may []readDomain
	// crashes are the crashes that each step takes.
	crashes []fault.CrashConfig
	// plain is the number of plain domains that the DB holds before the change.
	plain int
	// gone is the plain domain that the change may remove, or -1.
	gone int
}

const (
	// shiftGone is the domain that a shifted delete removes.
	shiftGone = 2
	// pointerSize is the size of one pointer in the index file, and placeOffset is the
	// offset in a pointer of the file key, offset, and size of its data.
	pointerSize = 26
	placeOffset = 16
	// blockSize is the size of a block of the fault FS.
	blockSize = 4096
)

// shiftTear is a crash during a delete that persists the index in place, as earlier
// releases do: a truncate of the index by one pointer, then one write of each pointer
// after the deleted one, each moved one slot left.
type shiftTear struct {
	// kept reports whether the byte of the index at off that the write changes
	// reaches the disk.
	kept func(off int) bool
	step string
	// loses is the number of durable domains that Open may lose. A tear in the end or
	// the place of a pointer can leave a slot that Open keeps in place of a whole
	// pointer, which earlier releases accept as their loss.
	loses int
	// cut is true when the truncate reaches the disk.
	cut bool
}

// pointerTears returns a crash after each pointer of the shifted write of an index of
// count domains, with and without the truncate.
func pointerTears(count int) []shiftTear {
	tears := make([]shiftTear, 0, 2*(count-shiftGone))
	for written := range count - shiftGone {
		for _, cut := range []bool{false, true} {
			tears = append(tears, shiftTear{
				kept: func(off int) bool { return off < (shiftGone+written)*pointerSize },
				step: fmt.Sprintf(
					"%d of %d shifted pointers, truncate kept %t",
					written,
					count-shiftGone-1,
					cut,
				),
				cut: cut,
			})
		}
	}
	return tears
}

// blockTears returns a crash for each set of the blocks of an index of count domains
// that the shifted write reaches, with and without the truncate.
func blockTears(count int) []shiftTear {
	blocks := (count*pointerSize + blockSize - 1) / blockSize
	tears := make([]shiftTear, 0, 2*(1<<blocks))
	for set := range 1 << blocks {
		for _, cut := range []bool{false, true} {
			tears = append(tears, shiftTear{
				kept: func(off int) bool { return set>>(off/blockSize)&1 == 1 },
				step: fmt.Sprintf(
					"blocks %03b of the shift, truncate kept %t",
					set,
					cut,
				),
				cut: cut,
			})
		}
	}
	return tears
}

// byteTears returns a crash that tears the shifted write of an index of count domains
// inside one pointer, at each byte, with the part before or after the tear reaching the
// disk, with and without the truncate. A sector boundary of a disk tears a pointer at
// any even byte. A tear in the start loses no domain, and a tear after it loses at most
// one.
func byteTears(count int) []shiftTear {
	at := count / 2 * pointerSize
	tears := make([]shiftTear, 0, 4*(pointerSize-1))
	for b := 1; b < pointerSize; b++ {
		for _, first := range []bool{true, false} {
			for _, cut := range []bool{false, true} {
				tears = append(tears, shiftTear{
					kept: func(off int) bool { return (off < at+b) == first },
					step: fmt.Sprintf(
						"byte %d of pointer %d, first part kept %t, truncate kept %t",
						b,
						count/2,
						first,
						cut,
					),
					loses: min(b/8, 1),
					cut:   cut,
				})
			}
		}
	}
	return tears
}

var _ = Describe("Torn index", func() {
	rangeOf := func(i int) telem.TimeRange {
		return (telem.TimeStamp(10*i+10) * telem.SecondTS).SpanRange(telem.Second)
	}
	// dataOf is the bytes of plain domain i, which no other domain holds.
	dataOf := func(i int) []byte { return []byte{byte(i), byte(i >> 8), 0xA5, 0x5A} }
	// plainOf returns the plain domain over tr, or -1.
	plainOf := func(tr telem.TimeRange, plain int) int {
		for i := range plain {
			if rangeOf(i) == tr {
				return i
			}
		}
		return -1
	}
	// readAll returns each domain of a DB that opens on fsys.
	readAll := func(ctx SpecContext, fsys xfs.FS, step string) []readDomain {
		GinkgoHelper()
		db, err := domain.Open(domain.Config{
			FS:              fsys,
			Instrumentation: PanicLogger(),
		})
		Expect(err).ToNot(HaveOccurred(), "crash at %s", step)
		iter := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
		var read []readDomain
		for ok := iter.SeekFirst(ctx); ok && len(read) <= 1000; ok = iter.Next() {
			r := MustSucceed(iter.OpenReader(ctx))
			data := make([]byte, r.Size())
			_, err := r.ReadAt(data, 0)
			Expect(err).ToNot(
				HaveOccurred(),
				"read of the domain over %s after a crash at %s",
				iter.TimeRange(),
				step,
			)
			Expect(r.Close()).To(Succeed())
			read = append(read, readDomain{tr: iter.TimeRange(), data: string(data)})
		}
		Expect(iter.Close()).To(Succeed())
		Expect(db.Close()).To(Succeed())
		return read
	}
	const (
		extendStart = 5000 * telem.SecondTS
		extendEnd1  = 5001 * telem.SecondTS
		extendEnd2  = 5002 * telem.SecondTS
	)
	extend1 := []byte{0xE1, 0xE2, 0xE3, 0xE4}
	extended := append(slices.Clone(extend1), 0xF1, 0xF2, 0xF3, 0xF4)
	backfill := (1015 * telem.SecondTS).SpanRange(telem.Second)
	backfillData := []byte{0xB1, 0xB2, 0xB3, 0xB4}

	DescribeTable("Should keep each durable domain whole, and read no bytes that no "+
		"write made, after a crash at any step of a persist of the index",
		func(ctx SpecContext, c tornCase) {
			disk := MustSucceed(fault.New(fault.Config{}))
			m := &indexImager{disk: disk, crashes: c.crashes}
			db := MustSucceed(domain.Open(domain.Config{
				FS:              indexImageFS{FS: disk, m: m},
				Instrumentation: PanicLogger(),
			}))
			for i := range c.plain {
				Expect(testutil.WriteDomain(ctx, db, rangeOf(i), dataOf(i))).
					To(Succeed())
			}
			c.change(ctx, db, func() {
				disk.Writeback()
				m.mu.Lock()
				m.armed = true
				m.mu.Unlock()
			})
			Expect(db.Close()).To(Succeed())
			Expect(m.err).ToNot(HaveOccurred())
			Expect(m.images).ToNot(BeEmpty())
			eachImage(m.images, func(img indexImage) {
				read := readAll(ctx, img.disk, img.step)
				for _, d := range read {
					if slices.Contains(c.may, d) {
						continue
					}
					i := plainOf(d.tr, c.plain)
					Expect(i).To(
						BeNumerically(">=", 0),
						"read a domain over %s, which no write made, after a crash at %s",
						d.tr,
						img.step,
					)
					Expect([]byte(d.data)).To(
						Equal(dataOf(i)),
						"read bytes of domain %d that no write made after a crash at %s",
						i,
						img.step,
					)
				}
				kept := set.New(read...)
				for i := range c.plain {
					if i == c.gone {
						continue
					}
					Expect(kept.Contains(
						readDomain{tr: rangeOf(i), data: string(dataOf(i))},
					)).To(
						BeTrue(),
						"lost durable domain %d after a crash at %s",
						i,
						img.step,
					)
				}
			})
		},
		Entry("of a write before the last domain", tornCase{
			plain:   400,
			gone:    -1,
			crashes: crashesOf(0.5),
			// The commit replaces the index, so the images also cover the data of the
			// new domain, which the replace makes durable before its rename.
			change: func(ctx SpecContext, db *domain.DB, arm func()) {
				arm()
				Expect(testutil.WriteDomain(ctx, db, backfill, backfillData)).
					To(Succeed())
			},
			may: []readDomain{{tr: backfill, data: string(backfillData)}},
		}),
		Entry("of a delete of a domain in the middle", tornCase{
			plain:   400,
			gone:    100,
			crashes: crashesOf(0.5),
			change: func(ctx SpecContext, db *domain.DB, arm func()) {
				arm()
				MustSucceed(
					db.Delete(ctx, rangeOf(100), fixedOffset(0), fixedOffset(4)),
				)
			},
		}),
		// Pointer 157 holds bytes 4082 to 4107, so a block boundary of the disk splits
		// it. Each block reaches the disk whole or not at all, as each sector of a disk
		// does, so the commit keeps the old or the new bytes of each part of the
		// pointer. A stale or short tail of the domain is fine.
		Entry("of a commit that extends the last domain across a block", tornCase{
			plain:   157,
			gone:    -1,
			crashes: crashesOf(0),
			change: func(ctx SpecContext, db *domain.DB, arm func()) {
				w := MustSucceed(
					db.OpenWriter(ctx, domain.WriterConfig{End: extendEnd2}),
				)
				Expect(w.SetStart(extendStart)).To(Succeed())
				MustSucceed(w.Write(extend1))
				Expect(w.CommitPrefix(ctx, extendEnd1, w.Len(), nil)).To(Succeed())
				MustSucceed(w.Write(extended[len(extend1):]))
				arm()
				Expect(w.CommitPrefix(ctx, extendEnd2, w.Len(), nil)).To(Succeed())
				Expect(w.Close()).To(Succeed())
			},
			may: []readDomain{
				{tr: extendStart.Range(extendEnd1), data: string(extend1)},
				{tr: extendStart.Range(extendEnd2), data: string(extend1)},
				{tr: extendStart.Range(extendEnd1), data: string(extended)},
				{tr: extendStart.Range(extendEnd2), data: string(extended)},
			},
		}),
	)

	DescribeTable(
		"Should keep each domain whose pointer the index holds whole, beyond "+
			"the loss that a tear may cause, and read no bytes that no write or tear made, "+
			"after a crash during a delete that shifts each later pointer one slot left in "+
			"place",
		func(ctx SpecContext, count int, tearsOf func(count int) []shiftTear) {
			// sizedOf is the bytes of domain i. The sizes differ, so the offsets and
			// sizes of two pointers differ in more than one byte.
			sizedOf := func(i int) []byte {
				return append(dataOf(i), bytes.Repeat([]byte{byte(i)}, i*97%300)...)
			}
			// spanOf is the range of domain i, which ends where the range of domain
			// i+1 starts, as the domains of one writer do.
			spanOf := func(i int) telem.TimeRange {
				return (telem.TimeStamp(10+i) * telem.SecondTS).SpanRange(telem.Second)
			}
			// domainOf returns the domain of the count domains over tr, or -1.
			domainOf := func(tr telem.TimeRange, count int) int {
				for i := range count {
					if spanOf(i) == tr {
						return i
					}
				}
				return -1
			}
			disk := MustSucceed(fault.New(fault.Config{}))
			db := MustSucceed(domain.Open(domain.Config{
				FS:              disk,
				Instrumentation: PanicLogger(),
			}))
			for i := range count {
				Expect(
					testutil.WriteDomain(ctx, db, spanOf(i), sizedOf(i)),
				).To(Succeed())
			}
			Expect(db.Close()).To(Succeed())
			disk.Writeback()
			old := MustSucceed(xfs.ReadFile(disk, "index.domain"))
			Expect(old).To(HaveLen(count * pointerSize))
			shifted := slices.Concat(
				old[:shiftGone*pointerSize],
				old[(shiftGone+1)*pointerSize:],
			)
			after := readDomain{
				tr:   spanOf(count),
				data: string(sizedOf(count)),
			}
			written := make(map[string]int, count)
			// files holds the bytes of each data file, by key.
			files := make(map[uint16][]byte)
			for i := range count {
				ptr := old[i*pointerSize : (i+1)*pointerSize]
				written[string(ptr)] = i
				key := binary.LittleEndian.Uint16(ptr[placeOffset:])
				if _, ok := files[key]; !ok {
					files[key] = MustSucceed(
						xfs.ReadFile(disk, fmt.Sprintf("%d.domain", key)),
					)
				}
			}
			for _, t := range tearsOf(count) {
				index := slices.Clone(old)
				if t.cut {
					index = index[:len(shifted)]
				}
				for off := range shifted {
					if t.kept(off) {
						index[off] = shifted[off]
					}
				}
				held := make(set.Set[int], count)
				// torn holds the domain that each slot torn across two pointers names:
				// its range, and the bytes of a data file at its place. Open cannot
				// always tell such a slot from a whole pointer, so a read of it is
				// allowed, but not over the range of a domain that the index holds
				// whole, unless Open lost that domain.
				var torn []readDomain
				for off := 0; off < len(index); off += pointerSize {
					slot := index[off : off+pointerSize]
					if i, ok := written[string(slot)]; ok {
						held.Add(i)
						continue
					}
					file := files[binary.LittleEndian.Uint16(slot[placeOffset:])]
					at := int(binary.LittleEndian.Uint32(slot[placeOffset+2:]))
					size := int(binary.LittleEndian.Uint32(slot[placeOffset+6:]))
					if at+size > len(file) {
						continue
					}
					torn = append(torn, readDomain{
						tr: telem.TimeRange{
							Start: telem.TimeStamp(binary.LittleEndian.Uint64(slot)),
							End: telem.TimeStamp(
								binary.LittleEndian.Uint64(slot[8:]),
							),
						},
						data: string(file[at : at+size]),
					})
				}
				image := MustSucceed(disk.Crash(fault.CrashConfig{}))
				f := MustSucceed(image.Open("index.domain", os.O_RDWR))
				Expect(f.Truncate(int64(len(index)))).To(Succeed())
				MustSucceed(f.WriteAt(index, 0))
				Expect(f.Close()).To(Succeed())
				expectKept := func(read []readDomain, step string) {
					GinkgoHelper()
					lost := make(set.Set[int])
					for i := range held {
						whole := readDomain{tr: spanOf(i), data: string(sizedOf(i))}
						if i != shiftGone && !slices.Contains(read, whole) {
							lost.Add(i)
						}
					}
					Expect(len(lost)).To(
						BeNumerically("<=", t.loses),
						"lost durable domains %v after a crash at %s",
						slices.Sorted(maps.Keys(lost)),
						step,
					)
					for _, d := range read {
						i := domainOf(d.tr, count)
						if d == after || (slices.Contains(torn, d) &&
							(!held.Contains(i) || lost.Contains(i))) {
							continue
						}
						Expect(i).To(
							BeNumerically(">=", 0),
							"read a domain over %s, which no write made, after a crash at %s",
							d.tr,
							step,
						)
						Expect([]byte(d.data)).To(
							Equal(sizedOf(i)),
							"read bytes of domain %d that no write made after a crash at %s",
							i,
							step,
						)
					}
				}
				expectKept(readAll(ctx, image, t.step), t.step)
				// The first write after Open persists the index that Open loaded.
				db := MustSucceed(domain.Open(domain.Config{
					FS:              image,
					Instrumentation: PanicLogger(),
				}))
				Expect(testutil.WriteDomain(ctx, db, after.tr, []byte(after.data))).
					To(Succeed())
				Expect(db.Close()).To(Succeed())
				step := t.step + ", then a write"
				read := readAll(ctx, image, step)
				Expect(read).To(
					ContainElement(after),
					"lost the write after a crash at %s",
					step,
				)
				expectKept(read, step)
			}
		},
		Entry("torn at each pointer", 40, pointerTears),
		// The index spans three blocks. One block boundary falls in the end time of a
		// pointer, and the other in the start time of a pointer.
		Entry("torn at each block", 400, blockTears),
		Entry("torn inside a pointer at each byte", 40, byteTears),
	)
})
