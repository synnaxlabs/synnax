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
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: a removal that fails after its Drop", func() {
	It("Should leave the key torn and not deleting, so that Keys lists it once, "+
		"refuse a create of the key until the next Open removes its directory, and "+
		"keep the channel that a later create makes", func(ctx SpecContext) {
		var (
			mem    = fstestutil.Intercept(xfs.NewMem())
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
			return readValues[telem.TimeStamp](ctx, db, key)
		}
		reopen := func() {
			GinkgoHelper()
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			db = openDBOnFS(ctx, mem)
			stop = StartRun(db.Run)
		}
		DeferCleanup(func(ctx SpecContext) {
			if db != nil {
				Expect(db.Close(ctx)).To(Succeed())
			}
		})
		failNext(mem, removeOf(dir), errDir)
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(mem),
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
		// The error can come before Run ends the removal, and Keys lists the key as
		// deleted until then.
		Eventually(ofKey).Should(Equal([]cesium.StoredKey{{Key: key}}))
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

var _ = Describe("Check: a late removal of a directory whose root sync fails", func() {
	It("Should list the key as deleted in Keys until its directory goes, then leave "+
		"it out of Keys and free to create, and keep the channel that the create "+
		"makes", func(ctx SpecContext) {
		var (
			mem       = fstestutil.Intercept(xfs.NewMem())
			idx, data = GenerateChannelKey(), GenerateChannelKey()
			keys      = []cesium.ChannelKey{idx, data}
			dir       = strconv.Itoa(int(data))
			types     = testutil.Types(withIndex(idx, data, telem.Int64T)...)
			errs      = make(chan error, 8)
			db        *cesium.DB
		)
		DeferCleanup(func(ctx SpecContext) {
			if db != nil {
				Expect(db.Close(ctx)).To(Succeed())
			}
		})
		refuseSync(mem, ".", dir)
		db = MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(mem),
			cesium.WithLogFileSize(minLogFileSize),
			cesium.WithErrorHandler(func(err error) { errs <- err }),
		))
		stop := StartRun(db.Run)
		write := func(first telem.TimeStamp, values ...int64) {
			GinkgoHelper()
			fr := telem.MultiFrame(keys, []telem.Series{
				telem.NewSeriesSecondsTSV(first, first+1),
				telem.NewSeries(values),
			})
			Expect(commitOn(ctx, db, idx, first*telem.SecondTS, types, fr)).
				To(Succeed())
		}
		values := func() []int64 {
			GinkgoHelper()
			return readValues[int64](ctx, db, data)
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
			MatchError(errSyncRefused),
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
		db = openDBOnFS(ctx, mem)
		StartRun(db.Run)
		Expect(values()).To(Equal([]int64{3, 4}))
		Expect(ofKey()).To(Equal([]cesium.StoredKey{{Key: data, Size: 16}}))
	})
})
