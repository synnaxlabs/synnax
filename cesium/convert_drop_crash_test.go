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
	"context"
	"os"
	"path"
	"slices"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// stepRemoveFS removes a directory as a real disk does: each file in it in name order,
// then the directory.
type stepRemoveFS struct{ xfs.FS }

func (f stepRemoveFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	return stepRemoveFS{FS: sub}, err
}

func (f stepRemoveFS) Remove(name string) error {
	info, err := f.Stat(name)
	if err == nil && info.IsDir() {
		infos, err := f.List(name)
		if err != nil {
			return err
		}
		for _, info := range infos {
			if err = f.Remove(path.Join(name, info.Name())); err != nil {
				return err
			}
		}
	}
	return f.FS.Remove(name)
}

// createFS calls onCreate with the base name of each file that a call may create.
type createFS struct {
	xfs.FS
	onCreate func(name string)
}

func (f createFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	return createFS{FS: sub, onCreate: f.onCreate}, err
}

func (f createFS) Open(name string, flag int) (xfs.File, error) {
	if flag&os.O_CREATE != 0 {
		f.onCreate(path.Base(name))
	}
	return f.FS.Open(name, flag)
}

var _ = Describe("A crash during the delete of a converted channel", func() {
	const (
		undone = "0000000000000001.seg.0000000000000001.undone"
		mark   = "0000000000000000.dropped"
	)
	var (
		disk    *fault.FS
		all     []cesium.ChannelKey
		data    cesium.ChannelKey
		want    map[cesium.ChannelKey][]byte
		crashAt = []fault.CrashConfig{
			{},
			{EntrySurvivalRate: 1, DataSurvivalRate: 1},
			{RunKey: 1, EntrySurvivalRate: 0.5, DataSurvivalRate: 1},
			{RunKey: 2, EntrySurvivalRate: 0.5, DataSurvivalRate: 1},
		}
	)
	BeforeEach(func(ctx SpecContext) {
		disk = MustSucceed(fault.New(fault.Config{}))
		root := oldRootOf("one-writer")
		Expect(oldlayout.Write(disk, root...)).To(Succeed())
		syncAll(disk, "")
		all, want = keysOf(root), heldBy(ctx, root)
		data = 0
		for _, k := range root {
			if !k.Channel.Virtual && !k.Channel.IsIndex &&
				len(want[k.Channel.Key]) > 0 {
				data = k.Channel.Key
			}
		}
		Expect(data).ToNot(BeZero())
	})
	namesOf := func(fs xfs.FS, key cesium.ChannelKey) []string {
		GinkgoHelper()
		dir := channelKeyToPath(key)
		if !MustSucceed(fs.Exists(dir)) {
			return nil
		}
		var names []string
		for _, info := range MustSucceed(fs.List(dir)) {
			names = append(names, info.Name())
		}
		return names
	}
	// checkGone opens image and expects each of deleted to be whole, when the crash
	// came before its delete, or gone but for the files of kept, now and after one more
	// open. It reports whether the delete held.
	checkGone := func(
		ctx context.Context,
		image *fault.FS,
		deleted []cesium.ChannelKey,
		kept []string,
	) bool {
		GinkgoHelper()
		others := slices.DeleteFunc(slices.Clone(all), func(k cesium.ChannelKey) bool {
			return slices.Contains(deleted, k)
		})
		held := false
		for range 2 {
			db := openDBOnFS(ctx, image)
			stop := StartRun(db.Run)
			Expect(db.WaitRemoved(ctx, deleted)).To(Succeed())
			Expect(bytesOf(ctx, db, others)).To(Equal(subsetOf(want, others)))
			live := slices.ContainsFunc(
				MustSucceed(db.Keys()),
				func(k cesium.StoredKey) bool {
					return slices.Contains(deleted, k.Key) && k.Size > 0
				},
			)
			if live {
				Expect(bytesOf(ctx, db, deleted)).To(Equal(subsetOf(want, deleted)))
			}
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			if live {
				return false
			}
			held = true
			for _, key := range deleted {
				Expect(namesOf(image, key)).To(ConsistOf(kept))
			}
		}
		return held
	}

	DescribeTable("Should leave the channel whole or remove its old files, at each "+
		"change of the disk", func(ctx SpecContext, withIndex bool, kept []string) {
		deleted := []cesium.ChannelKey{data}
		if withIndex {
			deleted = all
		}
		for _, key := range deleted {
			for _, name := range kept {
				writeInPlace(disk, path.Join(channelKeyToPath(key), name), []byte{1})
			}
		}
		syncAll(disk, "")
		_, closeFirst := openConverted(ctx, disk)
		closeFirst()
		syncAll(disk, "")
		var (
			mu     sync.Mutex
			images []*fault.FS
			armed  bool
			failed error
		)
		snaps := &snapFS{inner: disk, onEvent: func() {
			mu.Lock()
			defer mu.Unlock()
			if !armed || failed != nil {
				return
			}
			for _, cfg := range crashAt {
				image, err := disk.Crash(cfg)
				if err != nil {
					failed = err
					return
				}
				images = append(images, image)
			}
		}}
		db, closeDB := openConverted(ctx, stepRemoveFS{FS: snaps})
		Expect(afterOrphans(ctx, db)).To(Succeed())
		mu.Lock()
		armed = true
		mu.Unlock()
		Expect(db.Delete(deleted)).To(Succeed())
		Expect(db.WaitRemoved(ctx, deleted)).To(Succeed())
		mu.Lock()
		armed = false
		mu.Unlock()
		closeDB()
		Expect(failed).ToNot(HaveOccurred())
		held := 0
		for _, image := range images {
			if checkGone(ctx, image, deleted, kept) {
				held++
			}
		}
		Expect(held).To(BeNumerically(">", len(crashAt)))
	},
		Entry("of a data channel", false, nil),
		Entry("of an index and its data channels", true, nil),
		Entry("of a directory with a file of an undo", false, []string{undone}),
	)

	// markedImage returns the image of a crash while a read holds the files of data
	// after its Drop.
	markedImage := func(ctx context.Context) *fault.FS {
		GinkgoHelper()
		db, closeDB := openConverted(ctx, disk)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		var image *fault.FS
		Expect(iter.NextChunks(ctx, cesium.AutoSpan, func(cesium.Frame) error {
			Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
			Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{data})).To(Succeed())
			image = MustSucceed(disk.Crash(fault.CrashConfig{}))
			return nil
		})).To(BeTrue())
		Expect(iter.Close()).To(Succeed())
		closeDB()
		Expect(namesOf(image, data)).To(ContainElements("meta.json", mark))
		return image
	}

	It("Should remove the old files at the next open when a read held them after the "+
		"Drop, also when that removal is cut short", func(ctx SpecContext) {
		image := markedImage(ctx)
		// A removal takes the files one by one, so a crash can leave any of them.
		cut := MustSucceed(image.Crash(fault.CrashConfig{}))
		Expect(cut.Remove(path.Join(channelKeyToPath(data), "meta.json"))).To(Succeed())
		Expect(cut.SyncDir(channelKeyToPath(data))).To(Succeed())
		Expect(namesOf(cut, data)).To(ContainElement(HaveSuffix(".domain")))
		for _, fs := range []*fault.FS{image, cut} {
			Expect(checkGone(ctx, fs, []cesium.ChannelKey{data}, nil)).To(BeTrue())
		}
	})

	It("Should free the key and leave the directory to the next open when the sync "+
		"after the removals fails", func(ctx SpecContext) {
		dir := channelKeyToPath(data)
		errs := make(chan error, 10)
		db, closeDB := openConverted(ctx, syncRefuseFS{
			FS:      disk,
			target:  path.Join(dir, "meta.json"),
			synced:  dir,
			removed: &atomic.Bool{},
		}, cesium.WithErrorHandler(func(err error) { errs <- err }))
		Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
		Eventually(errs).Should(Receive(MatchError(errSyncRefused)))
		Eventually(db.Keys).ShouldNot(ContainElement(HaveField("Key", data)))
		Expect(namesOf(disk, data)).To(ConsistOf(mark))
		closeDB()
		Expect(checkGone(ctx, disk, []cesium.ChannelKey{data}, nil)).To(BeTrue())
	})

	It("Should set the mark aside in an undo, so that a new conversion keeps the "+
		"channel", func(ctx SpecContext) {
		image := markedImage(ctx)
		suffix := MustSucceed(cesium.UndoPointerLog(image))
		Expect(namesOf(image, data)).To(ContainElement(mark + suffix))
		Expect(namesOf(image, data)).ToNot(ContainElement(mark))
		for range 2 {
			db, closeDB := openConverted(ctx, image)
			Expect(bytesOf(ctx, db, all)).To(Equal(subsetOf(want, all)))
			closeDB()
		}
	})

	It("Should write no mark for a channel with no old files", func(ctx SpecContext) {
		native := MustSucceed(fault.New(fault.Config{}))
		var (
			mu      sync.Mutex
			created []string
		)
		db, closeDB := openConverted(ctx, createFS{
			FS: native,
			onCreate: func(name string) {
				mu.Lock()
				defer mu.Unlock()
				created = append(created, name)
			},
		})
		breakWrite(ctx, db, 10, 11, 12)
		Expect(db.Delete([]cesium.ChannelKey{breakData})).To(Succeed())
		Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{breakData})).To(Succeed())
		closeDB()
		Expect(created).To(ContainElement(HaveSuffix(".seg")))
		Expect(created).ToNot(ContainElement(mark))
		Expect(native.Exists(channelKeyToPath(breakData))).To(BeFalse())
	})
})

// subsetOf returns the entries of m for keys.
func subsetOf(
	m map[cesium.ChannelKey][]byte,
	keys []cesium.ChannelKey,
) map[cesium.ChannelKey][]byte {
	out := make(map[cesium.ChannelKey][]byte, len(keys))
	for _, key := range keys {
		out[key] = m[key]
	}
	return out
}
