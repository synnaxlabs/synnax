// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package storage_test

import (
	"os"
	"strconv"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/io/fs/testutil/pebblefs"
	"github.com/synnaxlabs/x/kv/pebblekv"
	. "github.com/synnaxlabs/x/testutil"
)

// powerCuts collects what a power cut can leave of a disk.
type powerCuts struct {
	disk *fault.FS

	mu     sync.Mutex
	done   bool
	err    error
	images []*fault.FS
}

// cut adds the images of a power cut now: the durable state alone, all of the state,
// and a part of the state that is not durable.
func (c *powerCuts) cut() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done || c.err != nil {
		return
	}
	for _, cfg := range []fault.CrashConfig{
		{},
		{DataSurvivalRate: 1, EntrySurvivalRate: 1},
		{
			RunKey:            uint64(len(c.images)),
			DataSurvivalRate:  0.5,
			TornRate:          0.5,
			EntrySurvivalRate: 0.5,
			EntriesOrdered:    true,
		},
	} {
		image, err := c.disk.Crash(cfg)
		if err != nil {
			c.err = err
			return
		}
		c.images = append(c.images, image)
	}
}

// end stops the cuts, and returns the images.
func (c *powerCuts) end() ([]*fault.FS, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.done = true
	return c.images, c.err
}

// cutFS cuts the power before and after each sync of a file or a directory, each
// rename, and each remove.
type cutFS struct {
	xfs.FS
	cuts *powerCuts
}

func (f cutFS) around(op func() error) error {
	f.cuts.cut()
	defer f.cuts.cut()
	return op()
}

func (f cutFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return cutFS{FS: sub, cuts: f.cuts}, nil
}

func (f cutFS) Open(name string, flag int) (xfs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return cutFile{File: file, fs: f}, nil
}

func (f cutFS) Remove(name string) error {
	return f.around(func() error { return f.FS.Remove(name) })
}

func (f cutFS) Rename(oldPath, newPath string) error {
	return f.around(func() error { return f.FS.Rename(oldPath, newPath) })
}

func (f cutFS) SyncDir(name string) error {
	return f.around(func() error { return f.FS.SyncDir(name) })
}

type cutFile struct {
	xfs.File
	fs cutFS
}

func (f cutFile) Sync() error { return f.fs.around(f.File.Sync) }

var _ = Describe(
	"Check: a power cut during the first open of Cesium on the pointer log",
	func() {
		DescribeTable(
			"Should open again from what the cut leaves, with the identity that "+
				"the metadata store holds",
			func(ctx SpecContext, converts bool) {
				disk := MustSucceed(fault.New(fault.Config{}))
				// Both stores lie on one disk, as they do in a storage directory.
				cfg := func(fs xfs.FS) storage.LayerConfig {
					return storage.LayerConfig{
						Dirname:              "data",
						Version:              "0.63.0",
						UpdateBackupDisabled: new(true),
						LogFileSize:          512 << 10,
						LogDeleteReserve:     64 << 10,
						KVFS:                 pebblefs.New(fs),
						TSFS:                 fs,
					}
				}
				var want map[cesium.ChannelKey][]byte
				if converts {
					// A Core before 0.63 leaves its stores at its version, with no
					// identity and a Cesium directory of the old layout.
					old := cfg(disk)
					old.Version = "0.62.0"
					l := MustSucceed(storage.OpenLayer(ctx, old))
					Expect(l.KV.Delete(ctx, []byte("cesium.identity"))).To(Succeed())
					Expect(l.Close(ctx)).To(Succeed())
					Expect(disk.Remove("data/cesium")).To(Succeed())
					writeOldOn(
						MustSucceed(disk.Sub("data/cesium")),
						1,
						indexCh.Key,
						dataCh.Key,
					)
					want = oldSamples(1)
					disk.Writeback()
				}

				cuts := &powerCuts{disk: disk}
				l, closeLayer := MustSucceed2(
					openOnLog(ctx, cfg(cutFS{FS: disk, cuts: cuts})),
				)
				images := MustSucceed(cuts.end())
				first := l.TS.Identity().DB
				Expect(closeLayer()).To(Succeed())

				kept, opened := 0, 0
				for i, image := range images {
					By("Opening what power cut " + strconv.Itoa(i) + " leaves")
					after := cfg(image)
					// A store below the newest format is one whose create the cut
					// stopped. Cesium opens after that create, so there is no head yet
					// that could lose its identity.
					if MustSucceed(pebblekv.RequiresMigration("data/kv", after.KVFS)) {
						files, err := image.List("data/cesium")
						Expect(errors.Skip(err, os.ErrNotExist)).To(Succeed())
						Expect(files).To(BeEmpty())
						continue
					}
					opened++
					l, closeLayer := MustSucceed2(openOnLog(ctx, after))
					id := l.TS.Identity().DB
					Expect(id).ToNot(BeZero())
					Expect(storedIdentity(l)).To(Equal(id))
					if id == first {
						kept++
					}
					if converts {
						Expect(samplesOf(ctx, l)).To(Equal(want))
					}
					Expect(closeLayer()).To(Succeed())
				}
				// The cuts come both before the first head is on the disk and after it.
				Expect(
					kept,
				).To(And(BeNumerically(">", 0), BeNumerically("<", opened)))
			},
			Entry("of a new database", false),
			Entry("that converts the old layout", true),
		)
	},
)
