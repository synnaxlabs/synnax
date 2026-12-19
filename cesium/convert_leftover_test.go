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
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap/zapcore"
)

// afterOrphans waits for the orphan pass of the Run of db: a delete of an empty time
// range waits for it and deletes nothing.
func afterOrphans(ctx context.Context, db *cesium.DB) error {
	return db.DeleteTimeRange(ctx, nil, telem.TimeRange{})
}

// writeInPlace writes b to the file name of fs with no temporary file, as the old
// layout wrote its files.
func writeInPlace(fs xfs.FS, name string, b []byte) {
	GinkgoHelper()
	dir := MustSucceed(fs.Sub(path.Dir(name)))
	f := MustSucceed(dir.Open(path.Base(name), os.O_CREATE|os.O_RDWR|os.O_TRUNC))
	MustSucceed(f.Write(b))
	Expect(f.Close()).To(Succeed())
}

// treeOf returns the bytes of each file under fs by its path.
func treeOf(fs xfs.FS) (map[string][]byte, error) {
	files := make(map[string][]byte)
	var walk func(dir string) error
	walk = func(dir string) error {
		infos, err := fs.List(dir)
		if err != nil {
			return err
		}
		for _, info := range infos {
			name := path.Join(dir, info.Name())
			if info.IsDir() {
				err = walk(name)
			} else {
				files[name], err = xfs.ReadFile(fs, name)
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	return files, walk("")
}

var _ = Describe("Leftovers of the old layout", func() {
	const (
		kept = "kept a file of an old compaction, which can hold the bytes of an old " +
			"data file"
		moved = "moved the file that the conversion read for a missing old data file " +
			"into place"
		unmoved = "failed to move the file that the conversion read for a missing " +
			"old data file into place"
	)
	// removable holds the leftovers that an open that holds the identity removes: a
	// directory that an old delete renamed, and the copy that an old truncate was
	// writing.
	removable := []string{
		"9-DELETE-77/meta.json",
		"9-DELETE-77/1.domain",
		"2/1-5.truncated.tmp",
	}
	// leftovers holds the leftovers that every open keeps: an old quarantine, the files
	// of old compactions whose data file exists, and a directory that the conversion
	// skips, with a copy of an old truncate in it.
	leftovers := []string{
		"2/1-5.truncated",
		"2/2.domain_gc",
		"3/1.domain_temp",
		"50/meta.json",
		"50/1.domain",
		"50/1-5.truncated.tmp",
	}
	var (
		disk *fault.FS
		keys []cesium.ChannelKey
		want map[cesium.ChannelKey][]byte
	)
	BeforeEach(func(ctx SpecContext) {
		disk = MustSucceed(fault.New(fault.Config{}))
		root := oldRootOf("one-writer")
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		keys = keysOf(root)
		want = heldBy(ctx, root)
		for i, name := range append(slices.Clone(removable), leftovers...) {
			writeInPlace(disk, name, []byte{byte(i), 1, 2})
		}
	})
	// convert converts disk at a first open, and returns the identity of its heads.
	convert := func(ctx SpecContext, opts ...cesium.Option) uint64 {
		GinkgoHelper()
		db, closeDB := openConverted(ctx, disk, opts...)
		Expect(bytesOf(ctx, db, keys)).To(Equal(want))
		Expect(afterOrphans(ctx, db)).To(Succeed())
		id := db.Identity().DB
		closeDB()
		return id
	}
	// reopen opens disk with the identity id, checks its samples, and waits for its
	// orphan pass.
	reopen := func(ctx SpecContext, id uint64, opts ...cesium.Option) {
		GinkgoHelper()
		db, closeDB := openConverted(
			ctx,
			disk,
			append([]cesium.Option{cesium.WithIdentity(id)}, opts...)...,
		)
		Expect(afterOrphans(ctx, db)).To(Succeed())
		Expect(bytesOf(ctx, db, keys)).To(Equal(want))
		closeDB()
	}

	It("Should keep every leftover at the conversion, and log each file of an old "+
		"compaction", func(ctx SpecContext) {
		before := filesOf(disk)
		ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
		convert(ctx, cesium.WithInstrumentation(ins))
		after := filesOf(disk)
		for _, name := range append(slices.Clone(removable), leftovers...) {
			Expect(after).To(HaveKeyWithValue(name, before[name]), name)
		}
		Expect(logs.FilterMessage(kept).AllUntimed()).To(ConsistOf(
			HaveField("Context", ContainElement(HaveField("String", "2/2.domain_gc"))),
			HaveField(
				"Context",
				ContainElement(HaveField("String", "3/1.domain_temp")),
			),
		))
	})

	It("Should log the files of an old compaction in the directory of a channel that "+
		"converts with no samples, and in one that the conversion skips",
		func(ctx SpecContext) {
			root := xfs.NewMem()
			Expect(oldlayout.Write(root, oldRootOf("three-samples")...)).To(Succeed())
			// A power loss can keep the renames of a compaction and lose its copy.
			Expect(root.Rename("2/1.domain", "2/1.domain_temp")).To(Succeed())
			writeInPlace(root, "2/1.domain", nil)
			writeInPlace(root, "50/1.domain_gc", []byte{1})
			ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
			db, closeDB := openConverted(ctx, root, cesium.WithInstrumentation(ins))
			Expect(afterOrphans(ctx, db)).To(Succeed())
			Expect(bytesOf(ctx, db, []cesium.ChannelKey{2})[2]).To(BeEmpty())
			closeDB()
			Expect(logs.FilterMessage(kept).AllUntimed()).To(ConsistOf(
				HaveField(
					"Context",
					ContainElement(HaveField("String", "2/1.domain_temp")),
				),
				HaveField(
					"Context",
					ContainElement(HaveField("String", "50/1.domain_gc")),
				),
			))
		})

	It("Should clean every channel directory when the removal of a renamed directory "+
		"fails, and remove that directory at the next open", func(ctx SpecContext) {
		// 1-DELETE-7 sorts before the directory of key 2 in a listing of the root.
		writeInPlace(disk, "1-DELETE-7/meta.json", []byte{1})
		id := convert(ctx)
		const orphan = "2/00000000000000ff.seg"
		writeInPlace(disk, orphan, []byte{1})
		// Each open also reports the skipped directory 50.
		errs := make(chan error, 16)
		db, closeDB := openConverted(
			ctx,
			WrapFaultyFS(disk, WithFailRemove("1-DELETE-7")),
			cesium.WithIdentity(id),
			cesium.WithErrorHandler(func(err error) { errs <- err }),
		)
		Expect(afterOrphans(ctx, db)).To(Succeed())
		Eventually(errs).Should(Receive(beMarked(cesium.ErrCleanFailed)))
		Expect(disk.Exists(orphan)).To(BeFalse())
		closeDB()
		reopen(ctx, id)
		Expect(disk.Exists("1-DELETE-7")).To(BeFalse())
	})

	It("Should clean every channel directory when the removal of a truncate copy "+
		"fails, and remove that copy at the next open", func(ctx SpecContext) {
		id := convert(ctx)
		// The directory of key 3 sorts after the directory of key 2, which holds the
		// copy.
		const orphan = "3/00000000000000ff.seg"
		writeInPlace(disk, orphan, []byte{1})
		// Each open also reports the skipped directory 50.
		errs := make(chan error, 16)
		db, closeDB := openConverted(
			ctx,
			WrapFaultyFS(disk, WithFailRemove("2/1-5.truncated.tmp")),
			cesium.WithIdentity(id),
			cesium.WithErrorHandler(func(err error) { errs <- err }),
		)
		Expect(afterOrphans(ctx, db)).To(Succeed())
		Eventually(errs).Should(Receive(beMarked(cesium.ErrCleanFailed)))
		Expect(disk.Exists(orphan)).To(BeFalse())
		Expect(disk.Exists("9-DELETE-77")).To(BeTrue())
		closeDB()
		reopen(ctx, id)
		Expect(disk.Exists("2/1-5.truncated.tmp")).To(BeFalse())
		Expect(disk.Exists("9-DELETE-77")).To(BeFalse())
	})

	It("Should remove the renamed directories and the truncate copies at an open "+
		"that holds the identity, and keep every other leftover and each skipped "+
		"directory", func(ctx SpecContext) {
		before := filesOf(disk)
		id := convert(ctx)
		for range 2 {
			reopen(ctx, id)
			after := filesOf(disk)
			for _, name := range removable {
				Expect(after).ToNot(HaveKey(name))
			}
			for _, name := range leftovers {
				Expect(after).To(HaveKeyWithValue(name, before[name]), name)
			}
			Expect(disk.Exists("9-DELETE-77")).To(BeFalse())
		}
	})

	It("Should keep every leftover through an undo and the conversion after it",
		func(ctx SpecContext) {
			before := filesOf(disk)
			id := convert(ctx)
			Expect(
				cesium.UndoPointerLog(disk),
			).To(Equal(fmt.Sprintf(".%016x.undone", id)))
			convert(ctx)
			after := filesOf(disk)
			for _, name := range append(slices.Clone(removable), leftovers...) {
				Expect(after).To(HaveKeyWithValue(name, before[name]), name)
			}
		})

	DescribeTable(
		"Should leave every sample and each file of an old compaction to the "+
			"old layout at an undo after the leftover removal",
		func(
			ctx SpecContext,
			compact func(),
			files ...string,
		) {
			// The old layout refuses a root with an invalid meta.json.
			Expect(disk.Remove("50")).To(Succeed())
			compact()
			before := filesOf(disk)
			reopen(ctx, convert(ctx))
			for _, name := range removable {
				Expect(disk.Exists(name)).To(BeFalse(), name)
			}
			MustSucceed(cesium.UndoPointerLog(disk))
			after := filesOf(disk)
			for _, name := range files {
				Expect(after).To(HaveKeyWithValue(name, before[name]), name)
			}
			old := openDBOnFS(ctx, disk)
			Expect(bytesOf(ctx, old, keys)).To(Equal(want))
			Expect(old.Close(ctx)).To(Succeed())
		},
		Entry("a _gc or a _temp file beside its data file", func() {},
			"2/1.domain", "2/2.domain_gc", "3/1.domain", "3/1.domain_temp"),
		Entry("a _temp file with no data file", func() {
			Expect(disk.Rename("2/1.domain", "2/1.domain_temp")).To(Succeed())
		}, "2/2.domain_gc", "3/1.domain_temp"),
		Entry("a _temp and a _gc file with no data file", func() {
			Expect(disk.Rename("2/1.domain", "2/1.domain_temp")).To(Succeed())
			writeInPlace(disk, "2/1.domain_gc", []byte{7, 8, 9})
		}, "2/1.domain_gc", "2/2.domain_gc", "3/1.domain_temp"),
	)

	It("Should read an old data file that only the file of its compaction holds, and "+
		"move that file into place at an open that holds the identity",
		func(ctx SpecContext) {
			Expect(disk.Rename("2/1.domain", "2/1.domain_temp")).To(Succeed())
			b := MustSucceed(xfs.ReadFile(disk, "2/1.domain_temp"))
			ins, logs := ObservedInstrumentation(zapcore.InfoLevel)
			id := convert(ctx, cesium.WithInstrumentation(ins))
			Expect(logs.FilterMessage(kept).FilterField(zapcore.Field{
				Key:    "file",
				Type:   zapcore.StringType,
				String: "2/1.domain_temp",
			}).AllUntimed()).To(ConsistOf(HaveField("Context", ContainElement(
				HaveField("Integer", int64(1)),
			))))
			Expect(disk.Exists("2/1.domain")).To(BeFalse())

			reopen(ctx, id, cesium.WithInstrumentation(ins))
			Expect(xfs.ReadFile(disk, "2/1.domain")).To(Equal(b))
			Expect(disk.Exists("2/1.domain_temp")).To(BeFalse())
			Expect(logs.FilterMessage(moved).Len()).To(Equal(1))
			reopen(ctx, id, cesium.WithInstrumentation(ins))
			Expect(logs.FilterMessage(moved).Len()).To(Equal(1))
		})

	It("Should read a file that it fails to move into place, and move it at the next "+
		"open", func(ctx SpecContext) {
		Expect(disk.Rename("2/1.domain", "2/1.domain_temp")).To(Succeed())
		id := convert(ctx)
		ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
		db, closeDB := openConverted(
			ctx,
			WrapFaultyFS(disk, WithFailRename("2/1.domain_temp")),
			cesium.WithIdentity(id),
			cesium.WithInstrumentation(ins),
		)
		Expect(afterOrphans(ctx, db)).To(Succeed())
		Expect(bytesOf(ctx, db, keys)).To(Equal(want))
		closeDB()
		Expect(logs.FilterMessage(unmoved).Len()).To(Equal(1))
		Expect(disk.Exists("2/1.domain_temp")).To(BeTrue())
		reopen(ctx, id)
		Expect(disk.Exists("2/1.domain")).To(BeTrue())
		Expect(disk.Exists("2/1.domain_temp")).To(BeFalse())
	})

	It("Should delete a time range inside old data files that only the files of their "+
		"compactions hold, as the old layout does", func(ctx SpecContext) {
		// One delete inside a pointer reads the stamps of key 1 and walks the strings
		// of key 3.
		stamps := telem.Series{DataType: telem.TimestampT, Data: want[1]}
		tr := telem.TimeRange{
			Start: stamps.ValueAt[telem.TimeStamp](3),
			End:   stamps.ValueAt[telem.TimeStamp](6),
		}
		mem := xfs.NewMem()
		Expect(oldlayout.Write(mem, oldRootOf("one-writer")...)).To(Succeed())
		old := openDBOnFS(ctx, mem)
		Expect(old.DeleteTimeRange(ctx, keys[1:], tr)).To(Succeed())
		want = bytesOf(ctx, old, keys)
		Expect(old.Close(ctx)).To(Succeed())
		for _, key := range []string{"1", "3"} {
			Expect(disk.Rename(key+"/1.domain", key+"/1.domain_temp")).To(Succeed())
		}
		db, closeDB := openConverted(ctx, disk)
		Expect(db.DeleteTimeRange(ctx, keys[1:], tr)).To(Succeed())
		Expect(bytesOf(ctx, db, keys)).To(Equal(want))
		closeDB()
	})

	It("Should remove the file of an old compaction that holds the only copy of an "+
		"old data file once a delete frees its last segment, and keep one beside its "+
		"data file and the copy of a compaction", func(ctx SpecContext) {
		Expect(disk.Rename("2/1.domain", "2/1.domain_temp")).To(Succeed())
		db, closeDB := openConverted(ctx, disk)
		id := db.Identity().DB
		Expect(db.DeleteTimeRange(
			ctx,
			[]cesium.ChannelKey{2, 3},
			telem.TimeRangeMax,
		)).To(Succeed())
		Eventually(func() []string {
			var left []string
			for name := range filesOf(disk) {
				if strings.Contains(name, ".domain") &&
					!strings.HasSuffix(name, "index.domain") &&
					!strings.HasSuffix(name, "counter.domain") &&
					(strings.HasPrefix(name, "2/") || strings.HasPrefix(name, "3/")) {
					left = append(left, name)
				}
			}
			return left
			// v0.62 made 3/5.domain with no samples, and no segment names it.
		}).Should(ConsistOf("2/2.domain_gc", "3/1.domain_temp", "3/5.domain"))
		closeDB()
		want[2], want[3] = []byte{}, []byte{}
		reopen(ctx, id)
	})

	It("Should keep the old data files of each channel whose index file the "+
		"conversion leaves unread", func(ctx SpecContext) {
		before := filesOf(disk)
		db, closeDB := openConverted(ctx, unsteadyFS{FS: disk, name: "1/index.domain"})
		Expect(db.Identity().Unread).To(ContainElement(
			HaveField("Name", "1/index.domain"),
		))
		id := db.Identity().DB
		closeDB()
		want = map[cesium.ChannelKey][]byte{1: {}, 2: {}, 3: {}}
		reopen(ctx, id)
		after := filesOf(disk)
		for name, b := range before {
			if strings.HasSuffix(name, ".domain") && !strings.HasPrefix(name, "9-") {
				Expect(after).To(HaveKeyWithValue(name, b), name)
			}
		}
	})

	It("Should reach the same files and samples from a crash at each event of the "+
		"leftover removal", func(ctx SpecContext) {
		Expect(disk.Rename("2/1.domain", "2/1.domain_temp")).To(Succeed())
		temp := MustSucceed(xfs.ReadFile(disk, "2/1.domain_temp"))
		id := convert(ctx)
		disk.Writeback()
		before := filesOf(disk)
		// done reports whether fs holds the files of a whole leftover removal.
		done := func(fs xfs.FS) error {
			files, err := treeOf(fs)
			if err != nil {
				return err
			}
			for _, name := range removable {
				if _, ok := files[name]; ok {
					return errors.Newf("leftover %s remains", name)
				}
			}
			for _, name := range leftovers {
				if !bytes.Equal(files[name], before[name]) {
					return errors.Newf("leftover %s changed", name)
				}
			}
			if !bytes.Equal(files["2/1.domain"], temp) {
				return errors.New("2/1.domain is not in place")
			}
			return nil
		}
		// check opens image, a crash image of the reopen, on a goroutine of that open,
		// so it returns errors and asserts nothing. A second open of the image ends
		// with the files of a whole removal.
		check := func(image *fault.FS) error {
			// The spec can end while a check runs, and GoRun panics off the Ginkgo
			// goroutine once its context ends, so a check ignores that end.
			ctx := context.WithoutCancel(ctx)
			for range 2 {
				db, err := cesium.Open(
					ctx,
					"",
					cesium.WithFS(image),
					cesium.WithPointerLog(),
					cesium.WithIdentity(id),
					cesium.WithLogFileSize(minLogFileSize),
				)
				if err != nil {
					return err
				}
				stop := GoRun(ctx, db.Run)
				err = afterOrphans(ctx, db)
				data, readErr := dataOf(ctx, db, keys)
				if err = errors.Join(err, readErr, stop(), db.Close(ctx)); err != nil {
					return err
				}
				if !maps.EqualFunc(data, want, bytes.Equal) {
					return errors.New("the read differs from the converted samples")
				}
			}
			return done(image)
		}
		var (
			mu       sync.Mutex
			taking   = true
			images   int
			failures []string
		)
		take := func() {
			mu.Lock()
			defer mu.Unlock()
			if !taking {
				return
			}
			image, err := disk.Crash(fault.CrashConfig{
				RunKey:            uint64(images),
				EntrySurvivalRate: 0.5,
				DataSurvivalRate:  0.5,
			})
			if err == nil {
				err = check(image)
			}
			if err != nil {
				failures = append(failures, fmt.Sprintf("image %d: %v", images, err))
			}
			images++
		}
		db, closeDB := openConverted(
			ctx,
			eventFS{FS: disk, onEvent: take},
			cesium.WithIdentity(id),
		)
		Expect(afterOrphans(ctx, db)).To(Succeed())
		mu.Lock()
		taking = false
		mu.Unlock()
		Expect(bytesOf(ctx, db, keys)).To(Equal(want))
		closeDB()
		Expect(images).To(BeNumerically(">", 3))
		Expect(failures).To(BeEmpty())
		Expect(done(disk)).To(Succeed())
	})
})
