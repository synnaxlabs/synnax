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
	"fmt"
	"path"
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

// tornCase is a change to a DB of plain domains that persists the index in a way that
// a crash can tear.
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
			for _, img := range m.images {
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
				for i := range c.plain {
					if i == c.gone {
						continue
					}
					Expect(read).To(
						ContainElement(
							readDomain{tr: rangeOf(i), data: string(dataOf(i))},
						),
						"lost durable domain %d after a crash at %s",
						i,
						img.step,
					)
				}
			}
		},
		Entry("of a write before the last domain", tornCase{
			plain:   400,
			gone:    -1,
			crashes: crashesOf(0.5),
			// The data of the domain is durable before its commit, so the images test
			// only the persist of the index.
			change: func(ctx SpecContext, db *domain.DB, arm func()) {
				w := MustSucceed(
					db.OpenWriter(ctx, domain.WriterConfig{End: backfill.End}),
				)
				Expect(w.SetStart(backfill.Start)).To(Succeed())
				MustSucceed(w.Write(backfillData))
				arm()
				Expect(w.Commit(ctx, backfill.End, nil)).To(Succeed())
				Expect(w.Close()).To(Succeed())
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
				Expect(w.Commit(ctx, extendEnd1, nil)).To(Succeed())
				MustSucceed(w.Write(extended[len(extend1):]))
				arm()
				Expect(w.Commit(ctx, extendEnd2, nil)).To(Succeed())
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
})
