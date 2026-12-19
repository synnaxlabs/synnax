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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Delete intents", func() {
	var (
		fsys fs.FS
		db   *cesium.DB
		errs chan error
	)
	BeforeEach(func() {
		DeferCleanup(func() { fsys, db, errs = nil, nil, nil })
	})
	// open opens db with no Run, since the specs close it themselves.
	open := func(ctx SpecContext) {
		GinkgoHelper()
		db = DeferCloseContext(openDBOnFS(
			ctx,
			fsys,
			cesium.WithErrorHandler(func(err error) { errs <- err }),
		))
	}
	BeforeEach(func(ctx SpecContext) {
		fsys = FileSystems["memFS"]()
		errs = make(chan error, 10)
		open(ctx)
	})
	create := func(ctx SpecContext) cesium.ChannelKey {
		GinkgoHelper()
		key := GenerateChannelKey()
		Expect(db.CreateChannel(ctx, cesium.Channel{
			Key:      key,
			IsIndex:  true,
			DataType: telem.TimestampT,
		})).To(Succeed())
		return key
	}
	size := func() int64 {
		GinkgoHelper()
		return MustSucceed(fsys.Stat("delete-intents")).Size()
	}
	// deleteAtClose deletes each key in its own call while an iterator holds them, then
	// closes db, so each intent is live at the next open.
	deleteAtClose := func(ctx context.Context, keys ...cesium.ChannelKey) {
		GinkgoHelper()
		i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: keys,
		}))
		for _, key := range keys {
			Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
		}
		Expect(db.Close(ctx)).To(MatchError(cesium.ErrOpen))
		Expect(i.Close()).To(Succeed())
		Expect(db.Close(ctx)).To(Succeed())
	}
	readAt := func(n int, off int64) []byte {
		GinkgoHelper()
		f := MustSucceed(fsys.Open("delete-intents", os.O_RDONLY))
		b := make([]byte, n)
		MustSucceed(f.ReadAt(b, off))
		Expect(f.Close()).To(Succeed())
		return b
	}
	writeAt := func(b []byte, off int64) {
		GinkgoHelper()
		f := MustSucceed(fsys.Open("delete-intents", os.O_RDWR))
		MustSucceed(f.WriteAt(b, off))
		Expect(f.Close()).To(Succeed())
	}

	It("Should write nothing for a key with no channel", func() {
		Expect(db.Delete([]cesium.ChannelKey{GenerateChannelKey()})).To(Succeed())
		Expect(size()).To(BeZero())
	})

	It("Should empty the file at an open with no live intent", func(ctx SpecContext) {
		key := create(ctx)
		Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
		Eventually(fsys.Exists).WithArguments(channelKeyToPath(key)).Should(BeFalse())
		Expect(db.Close(ctx)).To(Succeed())
		Expect(size()).To(BeNumerically(">", 0))
		open(ctx)
		Expect(size()).To(BeZero())
	})

	It("Should clear the intent of a key whose directory is gone", func(
		ctx SpecContext,
	) {
		key := create(ctx)
		deleteAtClose(ctx, key)
		Expect(fsys.Remove(channelKeyToPath(key))).To(Succeed())
		open(ctx)
		Expect(db.Close(ctx)).To(Succeed())
		open(ctx)
		Expect(size()).To(BeZero())
		Expect(errs).ToNot(Receive())
	})

	It("Should cut a torn last batch and keep the intents before it", func(
		ctx SpecContext,
	) {
		key := create(ctx)
		deleteAtClose(ctx, key)
		intent := size()
		writeAt([]byte{9, 9, 9}, intent)
		open(ctx)
		Expect(db.RetrieveChannel(ctx, key)).Error().
			To(MatchError(cesium.ErrChannelNotFound))
		Eventually(fsys.Exists).WithArguments(channelKeyToPath(key)).Should(BeFalse())
		Expect(db.Close(ctx)).To(Succeed())
		Expect(errs).ToNot(Receive())
		// The clear of the intent follows the intent, where the torn bytes were.
		Expect(size()).To(Equal(2 * intent))
	})

	It("Should report a damaged batch before an intact one, and keep the data of "+
		"its delete", func(ctx SpecContext) {
		damaged, intact := create(ctx), create(ctx)
		deleteAtClose(ctx, damaged, intact)
		// The checksum of the first batch is its bytes 4 to 7.
		writeAt([]byte{^readAt(1, 4)[0]}, 4)
		open(ctx)
		Eventually(errs).Should(Receive(SatisfyAll(
			MatchError(cesium.ErrDeletesDamaged),
			MatchError(ContainSubstring(
				"1 damaged batches of the delete intents come before an intact one",
			)),
		)))
		MustSucceed(db.RetrieveChannel(ctx, damaged))
		Expect(db.RetrieveChannel(ctx, intact)).Error().
			To(MatchError(cesium.ErrChannelNotFound))
		Eventually(fsys.Exists).WithArguments(channelKeyToPath(intact)).
			Should(BeFalse())
	})

	DescribeTable("Should report a batch whose count is damaged before an intact one, "+
		"and keep the intents after it", func(ctx SpecContext, count []byte) {
		damaged, intact := create(ctx), create(ctx)
		deleteAtClose(ctx, damaged, intact)
		// The count of the first batch is its bytes 0 to 3.
		writeAt(count, 0)
		open(ctx)
		Eventually(errs).Should(Receive(SatisfyAll(
			MatchError(cesium.ErrDeletesDamaged),
			MatchError(ContainSubstring(
				"1 damaged batches of the delete intents come before an intact one",
			)),
		)))
		MustSucceed(db.RetrieveChannel(ctx, damaged))
		Expect(db.RetrieveChannel(ctx, intact)).Error().
			To(MatchError(cesium.ErrChannelNotFound))
		Eventually(fsys.Exists).WithArguments(channelKeyToPath(intact)).
			Should(BeFalse())
	},
		Entry("a count past the bytes", []byte{0xFF, 0xFF, 0xFF, 0x7F}),
		Entry("a zero count", []byte{0, 0, 0, 0}),
	)

	Describe("Across a crash", func() {
		var disk *fault.FS
		BeforeEach(func() {
			DeferCleanup(func() { disk = nil })
		})
		BeforeEach(func() { disk = MustSucceed(fault.New(fault.Config{})) })
		openOn := func(ctx SpecContext, fsys fs.FS) *cesium.DB {
			GinkgoHelper()
			return DeferCloseContext(openDBOnFS(
				ctx,
				fsys,
				cesium.WithErrorHandler(func(err error) { errs <- err }),
			))
		}
		createOn := func(ctx SpecContext, db *cesium.DB) cesium.ChannelKey {
			GinkgoHelper()
			key := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key:      key,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})).To(Succeed())
			return key
		}

		It("Should make the removal of a directory durable before its intent clears",
			func(ctx SpecContext) {
				db := openOn(ctx, disk)
				key := createOn(ctx, db)
				Expect(disk.SyncDir("")).To(Succeed())
				Expect(db.Delete([]cesium.ChannelKey{key})).To(Succeed())
				Expect(db.Close(ctx)).To(Succeed())
				image := MustSucceed(disk.Crash(fault.CrashConfig{
					DataSurvivalRate: 1,
					EntriesOrdered:   true,
				}))
				db = openOn(ctx, image)
				Expect(db.RetrieveChannel(ctx, key)).Error().
					To(MatchError(cesium.ErrChannelNotFound))
			})

		It("Should read the intents again before it cuts them, so one bad read loses "+
			"none", func(ctx SpecContext) {
			db := openOn(ctx, disk)
			first, second := createOn(ctx, db), createOn(ctx, db)
			i := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
				Bounds:   telem.TimeRangeMax,
				Channels: []cesium.ChannelKey{first, second},
			}))
			Expect(db.Delete([]cesium.ChannelKey{first})).To(Succeed())
			Expect(db.Delete([]cesium.ChannelKey{second})).To(Succeed())
			Expect(db.Close(ctx)).To(MatchError(cesium.ErrOpen))
			Expect(i.Close()).To(Succeed())
			Expect(db.Close(ctx)).To(Succeed())
			image := MustSucceed(disk.Crash(fault.CrashConfig{
				DataSurvivalRate:  1,
				EntrySurvivalRate: 1,
				// The first block read of the image is the read of the intents at open.
				Image: fault.Config{ReadFaultAt: 1},
			}))
			db = openOn(ctx, image)
			Expect(image.ReadFaults()).To(HaveLen(1))
			for _, key := range []cesium.ChannelKey{first, second} {
				Expect(db.RetrieveChannel(ctx, key)).Error().
					To(MatchError(cesium.ErrChannelNotFound))
			}
			Expect(errs).ToNot(Receive())
		})
	})
})
