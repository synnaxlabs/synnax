// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package cesium_test

import (
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/sys/windows"
)

var _ = Describe("A file that another program holds for a moment", func() {
	var (
		dir  string
		root xfs.FS
		disk *fstestutil.Interceptor
	)
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		root = MustSucceed(xfs.Default.Sub(dir))
		disk = fstestutil.Intercept(root)
	})
	// holdFirst holds each file that match accepts during the first rename or removal
	// of it, which Windows then refuses. The spec fails when that holds no file.
	holdFirst := func(match func(name string) bool) {
		GinkgoHelper()
		met := make(set.Set[string])
		DeferCleanup(func() { Expect(met).ToNot(BeEmpty()) })
		disk.Add(func(c *fstestutil.Call) bool {
			return (c.Op == fstestutil.OpRename || c.Op == fstestutil.OpRemove) &&
				match(c.Path)
		}, func(c *fstestutil.Call, next func() error) error {
			defer GinkgoRecover()
			name := filepath.Join(dir, filepath.FromSlash(c.Path))
			if _, err := os.Stat(name); err != nil || met.Contains(c.Path) {
				return next()
			}
			met.Add(c.Path)
			release := fstestutil.Hold(name)
			err := next()
			release()
			Expect(err).To(Or(
				MatchError(windows.ERROR_SHARING_VIOLATION),
				MatchError(windows.ERROR_ACCESS_DENIED),
			), c.Path)
			return err
		})
	}
	each := func(string) bool { return true }
	named := func(name string) func(string) bool {
		return func(p string) bool { return p == name }
	}

	It("Should not stop an open that removes an incomplete head", func(
		ctx SpecContext,
	) {
		db, closeDB := breakOpen(ctx, root)
		switchLog(ctx, db, root, GenerateChannelKey(), minLogFileSize)
		closeDB()
		// A crash during the write of a head leaves its first sector zero.
		head := checkpoint.Name(2)
		f := MustSucceed(root.Open(head, os.O_RDWR))
		MustSucceed(f.WriteAt(make([]byte, 512), 0))
		Expect(f.Close()).To(Succeed())
		holdFirst(named(head))
		mustOpenDBOnFS(ctx, disk)
	})

	DescribeTable("Should not stop an open after a create that a crash cut short",
		func(ctx SpecContext, name string) {
			for _, file := range []string{checkpoint.Name(1), log.Name(1)} {
				Expect(xfs.WriteFile(root, file, make([]byte, minLogFileSize))).
					To(Succeed())
			}
			holdFirst(named(name))
			mustOpenDBOnFS(ctx, disk)
		},
		Entry("at its head", checkpoint.Name(1)),
		Entry("at its log", log.Name(1)),
	)

	It("Should not fail the live log when the header of the next log fails", func(
		ctx SpecContext,
	) {
		next := log.Name(2)
		var full atomic.Bool
		// The disk takes the first copy of the header and then has no room.
		disk.Add(func(c *fstestutil.Call) bool {
			return c.Op == fstestutil.OpWriteAt && c.Path == next && c.Offset > 0
		}, func(_ *fstestutil.Call, do func() error) error {
			if full.Load() {
				return syscall.ENOSPC
			}
			return do()
		})
		holdFirst(named(next))
		db := mustOpenDBOnFS(ctx, disk)
		live := MustSucceed(root.Stat(log.Name(1)))
		Eventually(func(g Gomega) {
			info, err := root.Stat(next)
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(info.Size()).To(Equal(live.Size()))
		}).Should(Succeed())
		full.Store(true)
		key := GenerateChannelKey()
		var i telem.TimeStamp
		more := func() error {
			i++
			return writeSeries(
				ctx,
				db,
				key,
				i*telem.SecondTS,
				telem.NewSeriesSecondsTSV(i),
				testutil.Channel{Key: key, IsIndex: true, DataType: telem.TimestampT},
			)
		}
		for MustSucceed(root.Exists(next)) {
			Expect(i).To(BeNumerically("<", 100_000))
			if err := more(); err != nil {
				Expect(err).To(MatchError(syscall.ENOSPC))
			}
		}
		full.Store(false)
		Eventually(more).WithTimeout(time.Minute).Should(Succeed())
	})

	It("Should not stop a restore", func(ctx SpecContext) {
		backup := xfs.NewMem()
		writeOldSamples(root)
		backUpMeta(root, backup)
		writePointerLog(ctx, root, rand.NewPCG(1, 2), 10)
		writeOldChannels(root, metaAddedCh)
		// The delete of this one has not finished, so a restore removes it.
		deleted := testutil.Channel{
			Key:      4,
			IsIndex:  true,
			DataType: telem.TimestampT,
		}
		writeOldChannels(root, deleted)
		writeOldDeletes(root, deleted.Key)
		holdFirst(each)
		Expect(cesium.RestoreMeta(disk, backup, "orphans")).To(Succeed())
		undoneIn(root)
		Expect(root.Exists(path.Join("orphans", channelKeyToPath(metaAddedCh.Key)))).
			To(BeTrue())
		Expect(root.Exists(channelKeyToPath(deleted.Key))).To(BeFalse())
		expectOldSamples(ctx, root)
	})

	It("Should not stop the removal of a conversion", func(ctx SpecContext) {
		writeOldSamples(root)
		id := writePointerLog(ctx, root, rand.NewPCG(1, 2), 10)
		holdFirst(each)
		Expect(cesium.RemoveConversion(disk, id)).To(BeTrue())
	})

	It("Should not stop a repair that sets a segment file aside", func(
		ctx SpecContext,
	) {
		db := openDBOnFS(ctx, root)
		stop := StartRun(db.Run)
		writeSamples(ctx, db, 10, metaIndexCh.Key, metaDataCh.Key)
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		id, _ := MustSucceed2(cesium.RootIdentity(root))
		for _, info := range MustSucceed(root.List("")) {
			if ext := path.Ext(info.Name()); ext == ".head" || ext == ".log" {
				Expect(root.Remove(info.Name())).To(Succeed())
			}
		}
		holdFirst(func(name string) bool { return strings.HasSuffix(name, ".seg") })
		rep := MustSucceed(cesium.Repair(
			ctx,
			"",
			func(cesium.Report) bool { return true },
			cesium.WithFS(disk),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithIdentity(id),
		))
		Expect(rep.Repaired).To(BeTrue())
		Expect(rep.Unrecovered).ToNot(BeEmpty())
	})
})
