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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/testutil/oldlayout"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// cancelAtWait cancels a delete when it starts waiting for the orphan pass.
type cancelAtWait struct {
	context.Context
	cancel context.CancelFunc
}

func (c cancelAtWait) Done() <-chan struct{} {
	c.cancel()
	return c.Context.Done()
}

var _ = Describe("Converted segments in parts", func() {
	const (
		file  = "1/1.domain"
		bound = 4096
		n     = 2*bound + 1
	)
	var (
		disk   xfs.FS
		stamps []telem.TimeStamp
		keys   = []cesium.ChannelKey{1}
	)
	BeforeEach(func(ctx SpecContext) {
		disk = xfs.NewMem()
		stamps = make([]telem.TimeStamp, n)
		ptrs := make([]oldlayout.Pointer, n)
		for i := range n {
			stamps[i] = telem.TimeStamp(i+1) * telem.SecondTS
			ptrs[i] = oldlayout.Pointer{
				TimeRange: stamps[i].Range(stamps[i] + 1),
				File:      1,
				Offset:    uint32(8 * i),
				Size:      8,
			}
		}
		Expect(oldlayout.Write(disk, oldlayout.Key{
			Channel: oldlayout.Channel{
				Name:     "time",
				Key:      1,
				IsIndex:  true,
				DataType: telem.TimestampT,
				Version:  3,
			},
			Counter:  1,
			Pointers: ptrs,
			Files:    map[uint16][]byte{1: telem.NewSeries(stamps).Data},
		})).To(Succeed())
		db := openDBOnFS(ctx, disk, cesium.WithPointerLog(), cesium.WithPartSize(1))
		_, first := MustSucceed2(checkpoint.Read(disk, 1))
		Expect(first.Channels[0].Len()).To(Equal(3))
		stop := StartRun(db.Run)
		Eventually(func() error {
			_, _, err := checkpoint.Read(disk, 2)
			return err
		}).WithTimeout(10 * time.Second).Should(Succeed())
		_, second := MustSucceed2(checkpoint.Read(disk, 2))
		Expect(second.Channels[0].Oldest).NotTo(BeZero())
		Expect(second.Channels[0].Len()).To(BeZero())
		Expect(bytesOf(ctx, db, keys)[1]).To(Equal(telem.NewSeries(stamps).Data))
		stop()
		Expect(db.Close(ctx)).To(Succeed())
	})

	remaining := func(ctx SpecContext, start int) {
		GinkgoHelper()
		Expect(disk.Exists(file)).To(BeTrue())
		db, closeDB := openConverted(ctx, disk, cesium.WithChunkSize(bound))
		Expect(
			bytesOf(ctx, db, keys)[1],
		).To(Equal(telem.NewSeries(stamps[start:]).Data))
		iter := MustSucceed(db.OpenIterator(cesium.IteratorConfig{
			Bounds:   telem.TimeRangeMax,
			Channels: keys,
		}))
		Expect(iter.SeekFirst(ctx)).To(BeTrue())
		// A delete during a call leaves the rest of the call its load and the file.
		var (
			frozen  []byte
			deleted bool
		)
		Expect(iter.NextChunks(ctx, telem.TimeSpanMax, func(fr cesium.Frame) error {
			for _, s := range fr.Get(1).Series {
				frozen = append(frozen, s.Data...)
			}
			if !deleted {
				deleted = true
				Expect(
					db.DeleteTimeRange(ctx, keys, nil, telem.TimeRangeMax),
				).To(Succeed())
				Expect(bytesOf(ctx, db, keys)[1]).To(BeEmpty())
				Expect(disk.Exists(file)).To(BeTrue())
			}
			return nil
		})).To(BeTrue())
		Expect(deleted).To(BeTrue())
		Expect(frozen).To(Equal(telem.NewSeries(stamps[start:]).Data))
		Eventually(
			disk.Exists,
		).WithArguments(file).
			WithTimeout(10 * time.Second).
			Should(BeFalse())
		Expect(iter.SeekFirst(ctx)).To(BeFalse())
		Expect(iter.Close()).To(Succeed())
		closeDB()
	}

	It(
		"Should wait for the part scan before deleting one of three segments",
		func(ctx SpecContext) {
			gated := &gateFS{FS: disk}
			db := openDBOnFS(ctx, gated, cesium.WithPointerLog())
			release := gated.arm(".part")
			stop := StartRun(db.Run)
			DeferCleanup(release)
			Eventually(gated.waiting).Should(BeClosed())
			waiting, cancel := context.WithCancel(ctx)
			defer cancel()
			tr := stamps[0].Range(stamps[bound])
			Expect(db.DeleteTimeRange(cancelAtWait{waiting, cancel}, keys, nil, tr)).
				To(MatchError(context.Canceled))
			Expect(disk.Exists(file)).To(BeTrue())
			release()
			Expect(db.DeleteTimeRange(ctx, keys, nil, tr)).To(Succeed())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			remaining(ctx, bound)
		},
	)

	It(
		"Should keep the file while replay takes a segment and puts another back",
		func(ctx SpecContext) {
			db, closeDB := openConverted(ctx, disk)
			Expect(
				db.DeleteTimeRange(ctx, keys, nil, stamps[0].Range(stamps[bound+1])),
			).To(Succeed())
			closeDB()
			gated := &gateFS{FS: disk}
			db = openDBOnFS(ctx, gated, cesium.WithPointerLog())
			release := gated.arm(".part")
			stop := StartRun(db.Run)
			DeferCleanup(release)
			Eventually(gated.waiting).Should(BeClosed())
			Expect(disk.Exists(file)).To(BeTrue())
			release()
			Expect(
				db.DeleteTimeRange(
					ctx,
					keys,
					nil,
					stamps[bound+1].Range(stamps[2*bound]),
				),
			).To(Succeed())
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			remaining(ctx, 2*bound)
		},
	)

	It(
		"Should retain the old bytes when a switch covers the last delete after a missed scan",
		func(ctx SpecContext) {
			failed := &unreadFS{FS: disk}
			failed.fail(".part")
			errs := make(chan error, 8)
			clock := timetestutil.NewClock(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
			db, closeDB := openConverted(ctx, failed, cesium.WithClock(clock),
				cesium.WithErrorHandler(func(err error) { errs <- err }))
			Eventually(errs).Should(Receive(MatchError(cesium.ErrPartReadFailed)))
			failed.fail("")
			Expect(db.DeleteTimeRange(ctx, keys, nil, telem.TimeRangeMax)).To(Succeed())
			Expect(db.CreateChannel(ctx, cesium.Channel{
				Key: 100, IsIndex: true, DataType: telem.TimestampT,
			})).To(Succeed())
			root := &partRoot{unreadFS: failed, clock: clock, db: db}
			root.switchLog(ctx)
			closeDB()
			Expect(xfs.ReadFile(disk, file)).To(Equal(telem.NewSeries(stamps).Data))
			db, closeDB = openConverted(ctx, disk)
			Expect(db.DeleteTimeRange(ctx, nil, nil, telem.TimeRange{})).To(Succeed())
			Expect(bytesOf(ctx, db, keys)[1]).To(BeEmpty())
			closeDB()
			Expect(xfs.ReadFile(disk, file)).To(Equal(telem.NewSeries(stamps).Data))
		},
	)

	It(
		"Should keep files of a key under an unreadable part until a later open",
		func(ctx SpecContext) {
			failed := &unreadFS{FS: disk}
			failed.fail(".part")
			errs := make(chan error, 8)
			db, closeDB := openConverted(
				ctx,
				failed,
				cesium.WithErrorHandler(func(err error) { errs <- err }),
			)
			Eventually(errs).Should(Receive(MatchError(cesium.ErrPartReadFailed)))
			failed.fail("")
			Expect(
				db.DeleteTimeRange(ctx, keys, nil, stamps[0].Range(stamps[bound])),
			).To(Succeed())
			closeDB()
			remaining(ctx, bound)
		},
	)
})
