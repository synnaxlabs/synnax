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
	"path"
	"strconv"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// failRemoveOnceFS fails the first Remove of name with err. Each later Remove of name
// goes through.
type failRemoveOnceFS struct {
	xfs.FS
	name   string
	err    error
	failed *atomic.Bool
}

func (f failRemoveOnceFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS = sub
	return f, nil
}

func (f failRemoveOnceFS) Remove(name string) error {
	if name == f.name && f.failed.CompareAndSwap(false, true) {
		return f.err
	}
	return f.FS.Remove(name)
}

var _ = Describe("Check: a removal that fails after its Drop", func() {
	It("Should leave the key torn and not deleting, so that Keys lists it once, "+
		"refuse a create of the key until the next Open removes its directory, and "+
		"keep the channel that a later create makes", func(ctx SpecContext) {
		var (
			mem    = xfs.NewMem()
			key    = GenerateChannelKey()
			dir    = strconv.Itoa(int(key))
			errDir = errors.New("the removal of the directory failed")
			failed = make(chan error, 8)
			db     *cesium.DB
			stop   func()
			ch     = testutil.Channel{
				Key:      key,
				IsIndex:  true,
				DataType: telem.TimestampT,
			}
		)
		write := func(second telem.TimeStamp) error {
			w, err := db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: []cesium.ChannelKey{key},
				Clock:    key,
				Start:    second * telem.SecondTS,
				Types:    testutil.Types(ch),
			})
			if err != nil {
				return err
			}
			_, _, err = w.Write(
				ctx, telem.UnaryFrame(key, telem.NewSeriesSecondsTSV(second)), nil,
			)
			if err == nil {
				_, _, err = w.Commit(ctx, nil)
			}
			return errors.Join(err, w.Close(ctx))
		}
		stamps := func() []telem.TimeStamp {
			GinkgoHelper()
			series := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)).Get(key).Series
			out := make([]telem.TimeStamp, 0, len(series))
			for _, s := range series {
				out = append(out, s.Unmarshal[telem.TimeStamp]()...)
			}
			return out
		}
		reopen := func() {
			GinkgoHelper()
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			db = MustSucceed(
				cesium.Open(
					ctx,
					"",
					cesium.WithFS(mem), heldIdentity(mem),
					cesium.WithPointerLog(),
					cesium.WithLogFileSize(minLogFileSize),
				),
			)
			stop = StartRun(db.Run)
		}
		DeferCleanup(func(ctx SpecContext) {
			if db != nil {
				Expect(db.Close(ctx)).To(Succeed())
			}
		})
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(failRemoveOnceFS{
				FS:     mem,
				name:   dir,
				err:    errDir,
				failed: new(atomic.Bool),
			}),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithErrorHandler(func(err error) { failed <- err }),
		))
		stop = StartRun(db.Run)
		Expect(write(1)).To(Succeed())
		Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
		Eventually(failed).Should(Receive(MatchError(errDir)))
		ofKey := func() []cesium.StoredKey {
			GinkgoHelper()
			var stored []cesium.StoredKey
			for _, k := range MustSucceed(db.Keys()) {
				if k.Key == key {
					stored = append(stored, k)
				}
			}
			return stored
		}
		Expect(ofKey()).To(Equal([]cesium.StoredKey{{Key: key}}))
		Expect(write(2)).To(MatchError(cesium.ErrChannelNotFound))
		reopen()
		Expect(mem.Exists(dir)).To(BeFalse())
		Expect(ofKey()).To(BeEmpty())
		Expect(write(3)).To(Succeed())
		Expect(stamps()).To(Equal([]telem.TimeStamp{3 * telem.SecondTS}))
		Expect(ofKey()).To(Equal([]cesium.StoredKey{{Key: key, Size: 8}}))
		reopen()
		Expect(stamps()).To(Equal([]telem.TimeStamp{3 * telem.SecondTS}))
		Expect(ofKey()).To(Equal([]cesium.StoredKey{{Key: key, Size: 8}}))
	})
})

// errRootSync is the error of the sync of the root that rootSyncRefuseFS refuses.
var errRootSync = errors.New("the sync of the root failed")

// rootSyncRefuseFS refuses the first sync of its root after the removal of name.
type rootSyncRefuseFS struct {
	xfs.FS
	dir, name string
	removed   *atomic.Bool
}

func (f rootSyncRefuseFS) Sub(name string) (xfs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	f.FS, f.dir = sub, path.Join(f.dir, name)
	return f, nil
}

func (f rootSyncRefuseFS) Remove(name string) error {
	err := f.FS.Remove(name)
	if err == nil && path.Join(f.dir, name) == f.name {
		f.removed.Store(true)
	}
	return err
}

func (f rootSyncRefuseFS) SyncDir(name string) error {
	if path.Join(f.dir, name) == "" && f.removed.Swap(false) {
		return errRootSync
	}
	return f.FS.SyncDir(name)
}

var _ = Describe("Check: a late removal of a directory whose root sync fails", func() {
	It("Should list the key as deleted in Keys until its directory goes, then leave "+
		"it out of Keys and free to create, and keep the channel that the create "+
		"makes", func(ctx SpecContext) {
		var (
			mem       = xfs.NewMem()
			idx, data = GenerateChannelKey(), GenerateChannelKey()
			keys      = []cesium.ChannelKey{idx, data}
			dir       = strconv.Itoa(int(data))
			types     = testutil.Types(
				testutil.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
				testutil.Channel{Key: data, Index: idx, DataType: telem.Int64T},
			)
			errs = make(chan error, 8)
			db   *cesium.DB
		)
		DeferCleanup(func(ctx SpecContext) {
			if db != nil {
				Expect(db.Close(ctx)).To(Succeed())
			}
		})
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(
				rootSyncRefuseFS{FS: mem, name: dir, removed: new(atomic.Bool)},
			),
			cesium.WithPointerLog(),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithErrorHandler(func(err error) { errs <- err }),
		))
		stop := StartRun(db.Run)
		write := func(first telem.TimeStamp, values ...int64) {
			GinkgoHelper()
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    idx,
				Start:    first * telem.SecondTS,
				Types:    types,
			}))
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(first, first+1),
				telem.NewSeries(values),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
		}
		values := func() []int64 {
			GinkgoHelper()
			fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
			out := make([]int64, 0, 2)
			for _, s := range fr.Get(data).Series {
				out = append(out, s.Unmarshal[int64]()...)
			}
			return out
		}
		ofKey := func() []cesium.StoredKey {
			GinkgoHelper()
			var stored []cesium.StoredKey
			for _, k := range MustSucceed(db.Keys()) {
				if k.Key == data {
					stored = append(stored, k)
				}
			}
			return stored
		}
		write(10, 1, 2)
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: []cesium.ChannelKey{data},
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		// The call holds the files of the key, so their removal comes after the
		// Drop, and Keys lists the key once, as deleted, until then.
		Expect(iter.NextChunks(ctx, cesium.AutoSpan, func(cesium.Frame) error {
			Expect(db.Delete([]cesium.ChannelKey{data})).To(Succeed())
			Expect(db.WaitRemoved(ctx, []cesium.ChannelKey{data})).To(Succeed())
			Expect(ofKey()).To(Equal([]cesium.StoredKey{{Key: data, Deleted: true}}))
			Expect(mem.Exists(dir)).To(BeTrue())
			return nil
		})).To(BeTrue())
		Expect(iter.Close()).To(Succeed())
		Eventually(errs).Should(Receive(SatisfyAll(
			MatchError(errRootSync),
			MatchError(
				ContainSubstring("failed to remove the files of a deleted channel"),
			),
		)))
		Expect(mem.Exists(dir)).To(BeFalse())
		Consistently(db.Keys).WithTimeout(500 * time.Millisecond).
			ShouldNot(ContainElement(HaveField("Key", data)))
		write(20, 3, 4)
		Expect(values()).To(Equal([]int64{3, 4}))
		Expect(ofKey()).To(Equal([]cesium.StoredKey{{Key: data, Size: 16}}))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
		db = MustSucceed(
			cesium.Open(
				ctx,
				"",
				cesium.WithFS(mem), heldIdentity(mem),
				cesium.WithPointerLog(),
				cesium.WithLogFileSize(minLogFileSize),
			),
		)
		StartRun(db.Run)
		Expect(values()).To(Equal([]int64{3, 4}))
		Expect(ofKey()).To(Equal([]cesium.StoredKey{{Key: data, Size: 16}}))
	})
})
