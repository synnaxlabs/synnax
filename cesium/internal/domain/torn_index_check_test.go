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

// tornCrashes keep each directory entry and tear the blocks of each write that is not
// durable: a block reaches the disk, or reaches it with only a prefix of its new bytes,
// or keeps its durable bytes.
var tornCrashes = func() []fault.CrashConfig {
	const keys = 16
	cfgs := make([]fault.CrashConfig, 0, keys)
	for key := range uint64(keys) {
		cfgs = append(cfgs, fault.CrashConfig{
			RunKey:            key,
			EntrySurvivalRate: 1,
			DataSurvivalRate:  0.5,
			TornRate:          0.5,
		})
	}
	return cfgs
}()

// indexImage is a crash image of a disk after one write of the index.
type indexImage struct {
	disk *fault.FS
	step string
}

// indexImager takes a crash image of disk for each of tornCrashes after each write of
// the index while armed.
type indexImager struct {
	disk   *fault.FS
	err    error
	images []indexImage
	writes int
	mu     sync.Mutex
	armed  bool
}

func (m *indexImager) take() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.armed {
		return
	}
	m.writes++
	for i, cfg := range tornCrashes {
		image, err := m.disk.Crash(cfg)
		if err != nil {
			m.err = errors.Join(m.err, err)
			continue
		}
		m.images = append(m.images, indexImage{
			disk: image,
			step: fmt.Sprintf("write %d of the index, crash %d", m.writes, i),
		})
	}
}

// indexImageFS calls its imager after each write of the index file.
type indexImageFS struct {
	xfs.FS
	m *indexImager
}

func (f indexImageFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || name != "index.domain" {
		return file, err
	}
	return indexImageFile{File: file, m: f.m}, nil
}

type indexImageFile struct {
	xfs.File
	m *indexImager
}

func (f indexImageFile) WriteAt(p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(p, off)
	f.m.take()
	return n, err
}

var _ = Describe("Torn index", func() {
	// domains is enough domains that the pointers after the one at index 100 span more
	// than one block of the disk.
	const domains = 400
	rangeOf := func(i int) telem.TimeRange {
		return (telem.TimeStamp(10*i+10) * telem.SecondTS).SpanRange(telem.Second)
	}
	// readable returns the time range of each domain of a DB that opens on fsys.
	readable := func(ctx SpecContext, fsys xfs.FS, step string) []telem.TimeRange {
		GinkgoHelper()
		db, err := domain.Open(domain.Config{
			FS:              fsys,
			Instrumentation: PanicLogger(),
		})
		Expect(err).ToNot(HaveOccurred(), "crash at %s", step)
		iter := db.OpenIterator(domain.IterRange(telem.TimeRangeMax))
		var read []telem.TimeRange
		for ok := iter.SeekFirst(ctx); ok && len(read) <= domains+1; ok = iter.Next() {
			read = append(read, iter.TimeRange())
		}
		Expect(iter.Close()).To(Succeed())
		Expect(db.Close()).To(Succeed())
		return read
	}

	DescribeTable("Should keep each domain that was durable before a rewrite of the "+
		"index that a crash tore, and no domain that no write made", func(
		ctx SpecContext,
		change func(SpecContext, *domain.DB),
		changed int,
		written telem.TimeRange,
	) {
		disk := MustSucceed(fault.New(fault.Config{}))
		m := &indexImager{disk: disk}
		db := MustSucceed(domain.Open(domain.Config{
			FS:              indexImageFS{FS: disk, m: m},
			Instrumentation: PanicLogger(),
		}))
		for i := range domains {
			Expect(testutil.WriteDomain(ctx, db, rangeOf(i), []byte{1, 2, 3, 4})).
				To(Succeed())
		}
		disk.Writeback()
		m.mu.Lock()
		m.armed = true
		m.mu.Unlock()
		change(ctx, db)
		Expect(db.Close()).To(Succeed())
		Expect(m.err).ToNot(HaveOccurred())
		Expect(m.images).ToNot(BeEmpty())
		made := set.New(written)
		for i := range domains {
			made.Add(rangeOf(i))
		}
		for _, img := range m.images {
			read := readable(ctx, img.disk, img.step)
			for _, tr := range read {
				Expect(made.Contains(tr)).To(
					BeTrue(),
					"kept domain %s, which no write made, after a crash at %s",
					tr,
					img.step,
				)
			}
			for i := range domains {
				if i == changed {
					continue
				}
				Expect(read).To(
					ContainElement(rangeOf(i)),
					"lost durable domain %d after a crash at %s",
					i,
					img.step,
				)
			}
		}
	},
		Entry(
			"of a write before the last domain",
			func(ctx SpecContext, db *domain.DB) {
				Expect(testutil.WriteDomain(
					ctx,
					db,
					(1015 * telem.SecondTS).SpanRange(telem.Second),
					[]byte{1, 2, 3, 4},
				)).To(Succeed())
			},
			-1,
			(1015*telem.SecondTS).SpanRange(telem.Second),
		),
		Entry(
			"of a delete of a domain in the middle",
			func(ctx SpecContext, db *domain.DB) {
				MustSucceed(
					db.Delete(ctx, rangeOf(100), fixedOffset(0), fixedOffset(4)),
				)
			},
			100,
			rangeOf(100),
		),
	)
})
