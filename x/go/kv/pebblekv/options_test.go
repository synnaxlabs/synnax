// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pebblekv_test

import (
	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/bloom"
	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/kv/pebblekv"
	. "github.com/synnaxlabs/x/kv/pebblekv/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Options", func() {
	It("Should use the given file system, cache, and logger", func() {
		fs := vfs.NewMem()
		cache := pebble.NewCache(int64(telem.Megabyte))
		DeferCleanup(cache.Unref)
		logger := NewNoopLogger()
		opts := pebblekv.Options(fs, cache, logger)
		Expect(opts.FS).To(BeIdenticalTo(fs))
		Expect(opts.Cache).To(BeIdenticalTo(cache))
		Expect(opts.Logger).To(Equal(logger))
		Expect(opts.EventListener).ToNot(BeNil())
	})

	It("Should tune the memtables and L0 for read-heavy workloads", func() {
		opts := pebblekv.Options(vfs.NewMem(), nil, NewNoopLogger())
		Expect(opts.FormatMajorVersion).To(Equal(pebble.FormatNewest))
		Expect(opts.MemTableSize).To(Equal(uint64(128 * telem.Megabyte)))
		Expect(opts.MemTableStopWritesThreshold).To(Equal(4))
		Expect(opts.L0CompactionThreshold).To(Equal(2))
		Expect(opts.L0CompactionFileThreshold).To(Equal(500))
		Expect(opts.L0StopWritesThreshold).To(Equal(12))
		Expect(opts.MaxOpenFiles).To(Equal(10000))
		Expect(opts.BytesPerSync).To(Equal(int(2 * telem.Megabyte)))
		Expect(opts.WALBytesPerSync).To(BeZero())
	})

	It("Should use 32 KB blocks and bloom filters on each level", func() {
		opts := pebblekv.Options(vfs.NewMem(), nil, NewNoopLogger())
		for _, l := range opts.Levels {
			Expect(l.BlockSize).To(Equal(32 << 10))
			Expect(l.IndexBlockSize).To(Equal(256 << 10))
			Expect(l.FilterPolicy).To(Equal(bloom.FilterPolicy(10)))
			Expect(l.FilterType).To(Equal(pebble.TableFilter))
		}
	})

	It("Should grow the target file size ten times per level from 64 MB", func() {
		opts := pebblekv.Options(vfs.NewMem(), nil, NewNoopLogger())
		size := int64(64 * telem.Megabyte)
		for _, s := range opts.TargetFileSizes {
			Expect(s).To(Equal(size))
			size *= 10
		}
	})

	It("Should open a DB", func() {
		opts := pebblekv.Options(vfs.NewMem(), nil, NewNoopLogger())
		db := MustSucceed(pebble.Open("", opts))
		Expect(db.Close()).To(Succeed())
	})
})
