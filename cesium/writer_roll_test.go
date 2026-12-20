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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xerrors "github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Writer rolls", func() {
	var idx, data cesium.ChannelKey
	BeforeEach(func() { idx, data = GenerateChannelKey(), GenerateChannelKey() })
	// open opens a database of 32-byte segment files on fs, and creates the channels.
	open := func(
		ctx context.Context,
		fs xfs.FS,
		opts ...cesium.Option,
	) (*cesium.DB, func() error) {
		GinkgoHelper()
		db := openDBOnFS(ctx, fs, append([]cesium.Option{
			cesium.WithPointerLog(),
			cesium.WithFileSizeCap(32 * telem.Byte),
		}, opts...)...)
		stop := GoRun(ctx, db.Run)
		return db, func() error { return xerrors.Join(stop(), db.Close(ctx)) }
	}
	create := func(ctx context.Context, db *cesium.DB) {
		GinkgoHelper()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
	}
	// write writes a sample of each key at each of seconds, and commits.
	write := func(ctx context.Context, w *cesium.Writer, seconds ...telem.TimeStamp) {
		GinkgoHelper()
		stamps := make([]telem.TimeStamp, len(seconds))
		values := make([]int64, len(seconds))
		for i, s := range seconds {
			stamps[i], values[i] = s*telem.SecondTS, int64(s)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{idx, data},
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
		), nil))
		MustSucceed2(w.Commit(ctx, nil))
	}
	openWriter := func(
		ctx context.Context,
		db *cesium.DB,
		start telem.TimeStamp,
	) *cesium.Writer {
		GinkgoHelper()
		return MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{idx, data},
			Clock:    idx,
			Start:    start * telem.SecondTS,
		}))
	}
	stored := func(ctx context.Context, db *cesium.DB) []int64 {
		GinkgoHelper()
		fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, data))
		values := make([]int64, 0, fr.Get(data).Len())
		for _, s := range fr.Get(data).Series {
			values = append(values, s.Unmarshal[int64]()...)
		}
		return values
	}

	It("Should keep only the synced samples after a crash between a commit that "+
		"fills a segment and the next Sync", func(ctx SpecContext) {
		disk := MustSucceed(fault.New(fault.Config{}))
		db, closeDB := open(ctx, disk)
		create(ctx, db)
		w := openWriter(ctx, db, 10)
		write(ctx, w, 10, 11)
		Expect(w.Sync(ctx)).To(Succeed())
		write(ctx, w, 12, 13, 14, 15)
		Expect(w.SyncDue()).To(Receive())
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		Expect(w.Close(ctx)).To(Succeed())
		Expect(closeDB()).To(Succeed())
		db, closeDB = open(ctx, image)
		DeferCleanup(func() { Expect(closeDB()).To(Succeed()) })
		Expect(stored(ctx, db)).To(Equal([]int64{10, 11}))
		w = openWriter(ctx, db, 20)
		write(ctx, w, 20, 21)
		Expect(w.Close(ctx)).To(Succeed())
		Expect(stored(ctx, db)).To(Equal([]int64{10, 11, 20, 21}))
	})

	Describe("SyncDue", func() {
		It("Should hold one value for several commits that fill segments, and none "+
			"after a commit that fills nothing", func(ctx SpecContext) {
			db, closeDB := open(ctx, xfs.NewMem())
			DeferCleanup(func() { Expect(closeDB()).To(Succeed()) })
			create(ctx, db)
			w := openWriter(ctx, db, 1)
			write(ctx, w, 1, 2)
			Expect(w.SyncDue()).ToNot(Receive())
			write(ctx, w, 3, 4)
			write(ctx, w, 5, 6, 7, 8)
			Expect(w.SyncDue()).To(Receive())
			Expect(w.SyncDue()).ToNot(Receive())
			Expect(w.Sync(ctx)).To(Succeed())
			write(ctx, w, 9)
			Expect(w.SyncDue()).ToNot(Receive())
			Expect(w.Close(ctx)).To(Succeed())
			Expect(stored(ctx, db)).To(Equal([]int64{1, 2, 3, 4, 5, 6, 7, 8, 9}))
		})

		It("Should return nil on the old layout", func(ctx SpecContext) {
			db := openDBOnFS(ctx, xfs.NewMem())
			DeferCleanup(func() { Expect(db.Close(ctx)).To(Succeed()) })
			create(ctx, db)
			w := openWriter(ctx, db, 1)
			Expect(w.SyncDue()).To(BeNil())
			Expect(w.Close(ctx)).To(Succeed())
		})
	})
})
